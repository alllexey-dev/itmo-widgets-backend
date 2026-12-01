package dev.alllexey.itmowidgets.backend.feature.sport.service

import dev.alllexey.itmowidgets.backend.feature.push.web.FcmPayload
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAttemptExecutor
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportAttemptKey
import dev.alllexey.itmowidgets.backend.feature.sport.model.SportQueueKind
import dev.alllexey.itmowidgets.backend.feature.sport.web.SportLessonDto
import java.time.Instant
import java.util.UUID

/** A committed reservation, not a promise that FCM has accepted or delivered it. */
data class SportNotificationIntent(
    val kind: SportQueueKind,
    val entryId: Long,
    val userId: UUID,
    val lessonId: Long,
    val attemptNumber: Int,
    val payload: FcmPayload,
    /** End of the entry's eligibility for this lesson; the push expires with it. */
    val deadline: Instant,
    /** The lesson of [payload], named in the iOS alert. */
    val lesson: SportLessonDto,
    /** Who executes this attempt, decided when it was reserved and recorded with it. */
    val executor: SportAttemptExecutor,
) {
    /** The attempt's identity: the push's `attempt` key and the agent event's id. */
    val key: SportAttemptKey get() = SportAttemptKey(kind, entryId, attemptNumber)
}
