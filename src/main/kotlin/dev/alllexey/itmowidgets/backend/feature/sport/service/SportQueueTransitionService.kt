package dev.alllexey.itmowidgets.backend.feature.sport.service

import dev.alllexey.itmowidgets.backend.feature.connections.model.ConnectionScope
import dev.alllexey.itmowidgets.backend.feature.connections.service.ClientReachability
import dev.alllexey.itmowidgets.backend.feature.push.persistence.DeviceRepository
import dev.alllexey.itmowidgets.backend.feature.push.web.SportAutoSignLessonsPayload
import dev.alllexey.itmowidgets.backend.feature.push.web.SportFreeSignLessonsPayload
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAttemptExecutor
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAutoSignEntity
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportFreeSignEntity
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportLesson.Companion.toDto
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportQueueCandidate
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportQueueKind
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportQueueRules
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportAutoSignEntryRepository
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportFreeSignEntryRepository
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.SportLessonRepository
import dev.alllexey.itmowidgets.backend.feature.sport.persistence.UserSportLessonRepository
import dev.alllexey.itmowidgets.backend.feature.sport.web.QueueEntryStatus
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.time.Instant
import java.util.UUID

/** Only IDs cross scheduler boundaries; every write reloads state after the owner lock. */
@Service
class SportQueueTransitionService(
    private val autoRepository: SportAutoSignEntryRepository,
    private val freeRepository: SportFreeSignEntryRepository,
    private val lessonRepository: SportLessonRepository,
    private val userRepository: UserRepository,
    private val userSportLessonRepository: UserSportLessonRepository,
    private val deviceRepository: DeviceRepository,
    private val agents: ClientReachability,
    private val attempts: SportAttemptService,
    private val clock: Clock,
) {
    @Transactional
    fun prepareAutoNotification(candidate: SportQueueCandidate, lessonId: Long, bindUnresolved: Boolean): SportNotificationIntent? {
        if (userRepository.lockById(candidate.userId) == null) return null
        val entry = autoRepository.findById(candidate.entryId).orElse(null) ?: return null
        if (entry.user.id != candidate.userId || entry.isCancelled || entry.status !in notifiableStatuses) return null
        if (bindUnresolved) {
            if (entry.status != QueueEntryStatus.WAITING || entry.realLesson != null) return null
        } else if (entry.realLesson?.id != lessonId) {
            return null
        }
        val lesson = lessonRepository.findById(lessonId).orElse(null) ?: return null
        if (!SportQueueRules.matches(entry.prediction, lesson)) return null
        val now = Instant.now(clock)
        if (userSportLessonRepository.existsByUserIdAndLessonId(candidate.userId, lessonId)) {
            entry.realLesson = lesson
            entry.status = QueueEntryStatus.SATISFIED
            entry.satisfiedAt = now
            return null
        }
        if (!lesson.end.toInstant().isAfter(now) || !entry.prediction.predictedEnd.toInstant().isAfter(now)) {
            entry.realLesson = lesson
            expire(entry, now)
            return null
        }
        val executor = executor(candidate.userId) ?: return null
        if (!canReserve(entry.lastNotifiedAt, entry.notificationAttempts, entry.maxNotificationAttempts, now)) return null

        entry.realLesson = lesson
        entry.notificationAttempts++
        entry.firstNotifiedAt = entry.firstNotifiedAt ?: now
        entry.lastNotifiedAt = now
        entry.status = notificationStatus(entry.notificationAttempts, entry.maxNotificationAttempts)
        val dto = lesson.toDto()
        return SportNotificationIntent(
            SportQueueKind.AUTO,
            candidate.entryId,
            candidate.userId,
            lessonId,
            entry.notificationAttempts,
            SportAutoSignLessonsPayload(listOf(dto)),
            lesson.end.toInstant(),
            dto,
            executor,
        ).also { attempts.recordReservation(it, now) }
    }

    @Transactional
    fun prepareFreeNotification(candidate: SportQueueCandidate, lessonId: Long): SportNotificationIntent? {
        if (userRepository.lockById(candidate.userId) == null) return null
        val entry = freeRepository.findById(candidate.entryId).orElse(null) ?: return null
        if (entry.user.id != candidate.userId || entry.lesson.id != lessonId || entry.isCancelled ||
            entry.status !in notifiableStatuses
        ) {
            return null
        }
        val now = Instant.now(clock)
        val deadline = SportQueueRules.freeDeadline(entry)
        if (!deadline.isAfter(now)) {
            expire(entry, now)
            return null
        }
        val executor = executor(candidate.userId) ?: return null
        if (!canReserve(entry.lastNotifiedAt, entry.notificationAttempts, entry.maxNotificationAttempts, now)) return null

        entry.notificationAttempts++
        entry.firstNotifiedAt = entry.firstNotifiedAt ?: now
        entry.lastNotifiedAt = now
        entry.status = notificationStatus(entry.notificationAttempts, entry.maxNotificationAttempts)
        val dto = entry.lesson.toDto()
        return SportNotificationIntent(
            SportQueueKind.FREE,
            candidate.entryId,
            candidate.userId,
            lessonId,
            entry.notificationAttempts,
            SportFreeSignLessonsPayload(listOf(dto)),
            deadline,
            dto,
            executor,
        ).also { attempts.recordReservation(it, now) }
    }

    @Transactional
    fun expireAutoEntry(candidate: SportQueueCandidate) {
        if (userRepository.lockById(candidate.userId) == null) return
        val entry = autoRepository.findById(candidate.entryId).orElse(null) ?: return
        if (entry.user.id != candidate.userId || entry.isCancelled || entry.status !in notifiableStatuses) return
        val now = Instant.now(clock)
        if (!entry.prediction.predictedEnd.toInstant().isAfter(now)) expire(entry, now)
    }

    @Transactional
    fun expireFreeEntry(candidate: SportQueueCandidate) {
        if (userRepository.lockById(candidate.userId) == null) return
        val entry = freeRepository.findById(candidate.entryId).orElse(null) ?: return
        if (entry.user.id != candidate.userId || entry.isCancelled || entry.status !in notifiableStatuses) return
        val now = Instant.now(clock)
        if (!SportQueueRules.freeDeadline(entry).isAfter(now)) expire(entry, now)
    }

    /** A separate proxy call after reservation commit; no managed state leaves this read. */
    @Transactional(readOnly = true)
    fun isIntentCurrent(intent: SportNotificationIntent): Boolean {
        if (intent.attemptNumber <= 0) return false
        val now = Instant.now(clock)
        return when (intent.kind) {
            SportQueueKind.AUTO -> {
                val entry = autoRepository.findById(intent.entryId).orElse(null) ?: return false
                val lesson = entry.realLesson ?: return false
                entry.user.id == intent.userId && !entry.isCancelled && lesson.id == intent.lessonId &&
                    isReservedAttempt(entry.status, entry.notificationAttempts, entry.maxNotificationAttempts, intent) &&
                    SportQueueRules.matches(entry.prediction, lesson) &&
                    !userSportLessonRepository.existsByUserIdAndLessonId(intent.userId, intent.lessonId) &&
                    lesson.end.toInstant().isAfter(now) && entry.prediction.predictedEnd.toInstant().isAfter(now)
            }

            SportQueueKind.FREE -> {
                val entry = freeRepository.findById(intent.entryId).orElse(null) ?: return false
                entry.user.id == intent.userId && !entry.isCancelled && entry.lesson.id == intent.lessonId &&
                    isReservedAttempt(entry.status, entry.notificationAttempts, entry.maxNotificationAttempts, intent) &&
                    SportQueueRules.freeDeadline(entry).isAfter(now)
            }
        }
    }

    /**
     * Who would execute an attempt now, or null when nobody would: without a device or an agent an attempt can only
     * burn the owner's quota, so the entry keeps waiting under the same owner lock until a registration appears. An
     * agent live for sport takes the attempt instead of the devices; an iOS device with alerts off counts as none: it
     * would spend an attempt nobody sees.
     */
    private fun executor(userId: UUID): SportAttemptExecutor? = when {
        agents.isLive(userId, ConnectionScope.SPORT) -> SportAttemptExecutor.AGENT
        deviceRepository.existsDeliverableByUserId(userId) -> SportAttemptExecutor.PUSH
        else -> null
    }

    private fun canReserve(lastAttempt: Instant?, attempts: Int, maximum: Int, now: Instant): Boolean =
        attempts < maximum && (lastAttempt == null || !lastAttempt.plusSeconds(DEBOUNCE_SECONDS).isAfter(now))

    private fun notificationStatus(attempts: Int, maximum: Int): QueueEntryStatus =
        if (attempts >= maximum) QueueEntryStatus.GAVE_UP_NOTIFYING else QueueEntryStatus.NOTIFIED

    private fun isReservedAttempt(status: QueueEntryStatus, attempts: Int, maximum: Int, intent: SportNotificationIntent): Boolean =
        attempts == intent.attemptNumber && (
            status == QueueEntryStatus.NOTIFIED || (status == QueueEntryStatus.GAVE_UP_NOTIFYING && attempts == maximum)
            )

    private fun expire(entry: SportAutoSignEntity, now: Instant) {
        entry.status = QueueEntryStatus.EXPIRED
        entry.expiredAt = now
    }

    private fun expire(entry: SportFreeSignEntity, now: Instant) {
        entry.status = QueueEntryStatus.EXPIRED
        entry.expiredAt = now
    }

    companion object {
        private const val DEBOUNCE_SECONDS = 15 * 60L

        /** Statuses of an entry that still holds a queue position and can be notified. */
        val notifiableStatuses = listOf(QueueEntryStatus.WAITING, QueueEntryStatus.NOTIFIED)
    }
}
