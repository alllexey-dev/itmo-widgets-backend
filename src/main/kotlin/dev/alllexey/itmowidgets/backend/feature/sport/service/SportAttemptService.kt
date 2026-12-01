package dev.alllexey.itmowidgets.backend.feature.sport.service

import dev.alllexey.itmowidgets.backend.feature.app.model.AppPlatform
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAttemptExecutor
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAttemptKey
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptOutcome
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptPriority
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportAttemptReportRequest
import dev.alllexey.itmowidgets.backend.platform.error.InvalidRequestDataException
import dev.alllexey.itmowidgets.backend.platform.error.NotFoundException
import dev.alllexey.itmowidgets.backend.platform.metrics.DailyCounters
import org.springframework.jdbc.core.JdbcTemplate
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Propagation
import org.springframework.transaction.annotation.Transactional
import java.sql.Timestamp
import java.time.Clock
import java.time.Instant
import java.time.OffsetDateTime
import java.util.UUID

/** The app that reports an attempt, as its `X-Client` (or `X-App-Version`) header names it; every part may be unknown. */
data class SportAttemptReporter(val installId: UUID?, val platform: AppPlatform?, val appVersion: String?)

/**
 * Diagnostics of sport attempts (docs/contracts/sport-automation.md, Attempt reports): one `sport_attempts` row per
 * reserved attempt, written in the reservation's transaction, and what devices report happened to it. Nothing here
 * changes queue state.
 */
@Service
class SportAttemptService(private val jdbc: JdbcTemplate, private val clock: Clock, counters: DailyCounters) {
    private val reserved = counters.counter(SportAttemptExecutor.METRIC)
    private val reports = counters.counter(SportAttemptOutcome.METRIC)
    private val firstReports = counters.counter(SportAttemptOutcome.FIRST_METRIC)
    private val priorities = counters.counter(SportAttemptPriority.METRIC)

    /** Part of the reservation: a rollback leaves neither the attempt nor its row nor its count. */
    @Transactional(propagation = Propagation.MANDATORY)
    fun recordReservation(intent: SportNotificationIntent, reservedAt: Instant) {
        jdbc.update(
            "INSERT INTO sport_attempts (queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at) " +
                "VALUES (?, ?, ?, ?, ?, ?, ?)",
            intent.kind.name,
            intent.entryId,
            intent.attemptNumber,
            intent.userId,
            intent.lessonId,
            intent.executor.name,
            Timestamp.from(reservedAt),
        )
        reserved.increment(intent.kind.name, intent.executor.name)
    }

    /**
     * Stores [request] once per attempt and install; a repeat changes nothing. An attempt that is unknown or not the
     * caller's is 404, whichever it is. Returns whether the report was stored now.
     */
    @Transactional
    fun report(userId: UUID, request: SportAttemptReportRequest, reporter: SportAttemptReporter): Boolean {
        val key = SportAttemptKey.parse(request.attempt) ?: throw InvalidRequestDataException("attempt is not a sport attempt key")
        val reason = request.reason
        if (reason != null && !REASON.matches(reason)) {
            throw InvalidRequestDataException("reason must be 1-32 characters of [a-z0-9_]")
        }
        checkInstant("receivedAt", request.receivedAt)
        request.startedAt?.let { checkInstant("startedAt", it) }
        checkInstant("finishedAt", request.finishedAt)

        // The lock makes the per-attempt cap exact under concurrent reports of the same attempt.
        val attempt = jdbc.query(
            "SELECT id, lesson_id FROM sport_attempts WHERE queue = ? AND entry_id = ? AND attempt = ? AND user_id = ? FOR UPDATE",
            { rs, _ -> rs.getLong("id") to rs.getLong("lesson_id") },
            key.kind.name,
            key.entryId,
            key.attemptNumber,
            userId,
        ).singleOrNull() ?: throw NotFoundException("Attempt not found")
        val (attemptId, lessonId) = attempt
        if (lessonId != request.lessonId) throw InvalidRequestDataException("lessonId is not the lesson of the attempt")

        val stored = jdbc.queryForObject(
            "SELECT count(*) FROM sport_attempt_reports WHERE attempt_id = ?",
            Int::class.java,
            attemptId,
        ) ?: 0
        if (stored >= MAX_REPORTS_PER_ATTEMPT) return false
        val inserted = jdbc.update(
            "INSERT INTO sport_attempt_reports (attempt_id, install_id, platform, app_version, outcome, reason, received_at, " +
                "started_at, finished_at, reported_at, priority, original_priority) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) " +
                "ON CONFLICT ON CONSTRAINT uq_sport_attempt_reports DO NOTHING",
            attemptId,
            reporter.installId,
            reporter.platform?.name,
            reporter.appVersion,
            request.outcome.name,
            reason,
            Timestamp.from(request.receivedAt.toInstant()),
            request.startedAt?.let { Timestamp.from(it.toInstant()) },
            Timestamp.from(request.finishedAt.toInstant()),
            Timestamp.from(clock.instant()),
            request.priority?.name,
            request.originalPriority?.name,
        ) == 1
        if (inserted) {
            reports.increment(key.kind.name, request.outcome.name)
            if (stored == 0) firstReports.increment(key.kind.name)
            val (sent, arrived) = request.originalPriority to request.priority
            if (sent != null && arrived != null) priorities.increment(sent.name, arrived.name)
        }
        return inserted
    }

    /** Deletes at most [limit] attempts reserved before [cutoff] with their reports; returns the attempts deleted. */
    @Transactional
    fun deleteBatchBefore(cutoff: Instant, limit: Int): Int = jdbc.update(
        "DELETE FROM sport_attempts WHERE id IN (SELECT id FROM sport_attempts WHERE reserved_at < ? ORDER BY id LIMIT ?)",
        Timestamp.from(cutoff),
        limit,
    )

    /** A device clock may be off by any amount and is stored as sent; only a value no clock shows is refused. */
    private fun checkInstant(field: String, value: OffsetDateTime) {
        val instant = value.toInstant()
        if (instant.isBefore(EARLIEST) || !instant.isBefore(LATEST)) {
            throw InvalidRequestDataException("$field must be between 2000 and 2100")
        }
    }

    companion object {
        /** Two phones and a tablet with room to spare; more installs of one user for one attempt are not stored. */
        const val MAX_REPORTS_PER_ATTEMPT = 5

        private val REASON = Regex("^[a-z0-9_]{1,32}$")
        private val EARLIEST: Instant = Instant.parse("2000-01-01T00:00:00Z")
        private val LATEST: Instant = Instant.parse("2100-01-01T00:00:00Z")
    }
}
