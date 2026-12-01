package dev.alllexey.itmowidgets.backend.feature.sport.model

/**
 * The identity of one reserved sport attempt on the wire: `sport-<queue>:<entryId>:<attempt>`, e.g. `sport-free:42:3`.
 * Devices get it as the FCM data key `attempt`, agents as the event id, and both hand it back unchanged.
 */
data class SportAttemptKey(val kind: SportQueueKind, val entryId: Long, val attemptNumber: Int) {
    val wire: String get() = "sport-${kind.name.lowercase()}:$entryId:$attemptNumber"

    override fun toString(): String = wire

    companion object {
        const val MAX_LENGTH = 64

        private val FORMAT = Regex("^sport-(auto|free):([1-9][0-9]{0,17}):([1-9][0-9]{0,8})$")

        /** The key, or null when [value] is not one Backend could have issued. */
        fun parse(value: String): SportAttemptKey? {
            if (value.length > MAX_LENGTH) return null
            val (kind, entry, attempt) = FORMAT.matchEntire(value)?.destructured ?: return null
            return SportAttemptKey(SportQueueKind.valueOf(kind.uppercase()), entry.toLong(), attempt.toInt())
        }
    }
}
