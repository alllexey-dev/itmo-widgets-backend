package dev.alllexey.itmowidgets.backend.feature.sport.web

import dev.alllexey.itmowidgets.backend.platform.metrics.DailyMetric
import java.time.OffsetDateTime

/**
 * What a device says happened to one sport attempt (`POST /api/sport/attempts/report`). Diagnostics only: queue state
 * stays with `mark-satisfied` and `cancel`. The instants are the device's clock, stored as sent.
 */
data class SportAttemptReportRequest(
    /** The FCM data key `attempt` of the push: `sport-<auto|free>:<entryId>:<attempt>`. */
    val attempt: String,
    val lessonId: Long,
    val outcome: SportAttemptOutcome,
    /** A short machine code, `[a-z0-9_]{1,32}`; an open set stored as sent. */
    val reason: String? = null,
    /** When FCM handed the message to the app. */
    val receivedAt: OffsetDateTime,
    /** When the booking work started; null when it never did. */
    val startedAt: OffsetDateTime? = null,
    /** When the device was done with the attempt. */
    val finishedAt: OffsetDateTime,
    /** The FCM priority the message arrived with (Android `RemoteMessage.getPriority()`); null on iOS and older apps. */
    val priority: SportAttemptPriority? = null,
    /** The FCM priority the message was sent with (`getOriginalPriority()`); null on iOS and older apps. */
    val originalPriority: SportAttemptPriority? = null,
)

/**
 * A request-only enum: Backend never answers it. Android's `RemoteMessage.PRIORITY_*` constants; `UNKNOWN` covers
 * anything else the platform reports.
 */
enum class SportAttemptPriority {
    HIGH,
    NORMAL,
    UNKNOWN,
    ;

    companion object {
        /** Reports that name both priorities, by the one sent with (dim1) and the one arrived with (dim2). */
        val METRIC = DailyMetric("sport_attempt_priority")
    }
}

/** A request-only enum: Backend never answers it. */
enum class SportAttemptOutcome {
    /** MyITMO booked the lesson. */
    BOOKED,

    /** MyITMO refused explicitly. */
    REJECTED,

    /** No place was left. */
    FULL,

    /** No answer from MyITMO; `reason` says why. */
    FAILED,

    /** The device decided not to book; `reason` says why. */
    SKIPPED,
    ;

    companion object {
        /** Every stored report, by queue (dim1) and outcome (dim2). */
        val METRIC = DailyMetric("sport_attempt_report")

        /** The first stored report of an attempt, by queue (dim1): reserved minus this is "never reported". */
        val FIRST_METRIC = DailyMetric("sport_attempt_reported")
    }
}
