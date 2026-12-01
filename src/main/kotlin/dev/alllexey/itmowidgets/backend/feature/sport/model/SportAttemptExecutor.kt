package dev.alllexey.itmowidgets.backend.feature.sport.model

import dev.alllexey.itmowidgets.backend.platform.metrics.DailyMetric

/**
 * Who executes a reserved sport attempt, decided once when it is reserved: the owner's devices through a push, or the
 * owner's self-hosted agent live for `sport` through its event log. Counted per day as [METRIC] with the queue as dim1.
 */
enum class SportAttemptExecutor {
    PUSH,
    AGENT,
    ;

    companion object {
        val METRIC = DailyMetric("sport_attempt")
    }
}
