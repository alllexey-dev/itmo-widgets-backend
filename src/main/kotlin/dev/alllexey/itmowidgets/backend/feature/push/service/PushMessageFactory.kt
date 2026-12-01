package dev.alllexey.itmowidgets.backend.feature.push.service

import com.google.firebase.messaging.AndroidConfig
import com.google.firebase.messaging.ApnsConfig
import com.google.firebase.messaging.Aps
import com.google.firebase.messaging.ApsAlert
import com.google.firebase.messaging.Message
import org.springframework.stereotype.Component
import java.time.Clock
import java.time.Duration
import java.time.Instant

/**
 * Builds the firebase-admin message for one device.
 *
 * Android messages stay data-only: 2.0.1 would display a `notification` block itself, and 2.1/2.2 would not get
 * `onMessageReceived` for it in the background. HIGH priority wakes a dozing device; the TTL drops a message that
 * would arrive after it stopped being actionable.
 *
 * iOS messages are alerts: iOS throttles silent pushes and never delivers them after a force-quit, while an alert with
 * `mutable-content` reaches the Notification Service Extension. FCM passes `data` and `recipient_isu` as custom keys
 * of the APNs payload.
 */
@Component
class PushMessageFactory(private val clock: Clock) {
    /**
     * [extraData] are top-level data keys next to `recipient_isu`, outside the stable `{type, payload}` envelope, like
     * the sport push's `attempt`; released clients read only `data` and `recipient_isu` and ignore the rest.
     */
    fun dataMessage(
        token: String?,
        envelope: String,
        recipientIsu: Int,
        expiresAt: Instant,
        extraData: Map<String, String> = emptyMap(),
    ): Message = Message.builder()
        .setToken(token)
        .putData("data", envelope)
        // Outside the stable {type, payload} envelope; older clients ignore this extra key.
        .putData("recipient_isu", recipientIsu.toString())
        .putAllData(checkedExtraData(extraData))
        .setAndroidConfig(
            AndroidConfig.builder()
                .setPriority(AndroidConfig.Priority.HIGH)
                .setTtl(ttlUntil(expiresAt).toMillis())
                .build(),
        )
        .build()

    fun alertMessage(
        token: String?,
        envelope: String,
        recipientIsu: Int,
        expiresAt: Instant,
        alert: PushAlert,
        extraData: Map<String, String> = emptyMap(),
    ): Message {
        val size = estimatedApnsBytes(envelope, alert, checkedExtraData(extraData))
        check(size <= MAX_APNS_BYTES) { "APNs payload of about $size bytes exceeds $MAX_APNS_BYTES" }
        val aps = Aps.builder()
            .setAlert(
                ApsAlert.builder()
                    .setTitleLocalizationKey(alert.titleLocKey)
                    .setLocalizationKey(alert.locKey)
                    .addAllLocalizationArgs(alert.locArgs)
                    .build(),
            )
            .setMutableContent(true)
            .setThreadId(alert.threadId)
            .putCustomData("interruption-level", alert.interruptionLevel.wire)
            .build()
        return Message.builder()
            .setToken(token)
            .putData("data", envelope)
            .putData("recipient_isu", recipientIsu.toString())
            .putAllData(extraData)
            .setApnsConfig(
                ApnsConfig.builder()
                    .putHeader("apns-push-type", "alert")
                    .putHeader("apns-priority", "10")
                    .putHeader("apns-collapse-id", alert.collapseId)
                    .putHeader("apns-expiration", apnsExpiration(expiresAt))
                    .setAps(aps)
                    .build(),
            )
            .build()
    }

    /** Zero past the deadline (FCM then tries once, without storing), never above FCM's maximum. */
    private fun ttlUntil(expiresAt: Instant): Duration {
        val remaining = Duration.between(Instant.now(clock), expiresAt)
        return remaining.coerceIn(Duration.ZERO, MAX_TTL)
    }

    /** Epoch seconds; `0` past the deadline, which APNs reads as "try once, do not store", like a zero Android TTL. */
    private fun apnsExpiration(expiresAt: Instant): String =
        if (expiresAt.isAfter(Instant.now(clock))) expiresAt.epochSecond.toString() else "0"

    /**
     * `data` is a JSON string inside the payload, so every quote and backslash in it gains an escape. Each extra key
     * is one more custom key of the APNs payload.
     */
    private fun estimatedApnsBytes(envelope: String, alert: PushAlert, extraData: Map<String, String>): Int =
        envelope.utf8Size() + envelope.count { it == '"' || it == '\\' } +
            alert.locArgs.sumOf { it.utf8Size() + JSON_STRING_OVERHEAD } +
            extraData.entries.sumOf { (key, value) -> key.utf8Size() + value.utf8Size() + JSON_PAIR_OVERHEAD } + APS_RESERVE

    /** An extra key never replaces `data` or `recipient_isu` nor takes a name FCM reserves. */
    private fun checkedExtraData(extraData: Map<String, String>): Map<String, String> = extraData.onEach { (key, _) ->
        require(EXTRA_KEY.matches(key) && key !in RESERVED_KEYS && !key.startsWith("google") && !key.startsWith("gcm")) {
            "FCM data key $key is reserved or malformed"
        }
    }

    private fun String.utf8Size() = toByteArray(Charsets.UTF_8).size

    companion object {
        /** FCM rejects a longer Android TTL. */
        val MAX_TTL: Duration = Duration.ofDays(28)

        /** APNs rejects a larger alert payload. */
        const val MAX_APNS_BYTES = 4096

        /** Quotes and a comma around one string. */
        private const val JSON_STRING_OVERHEAD = 3

        /** Two quoted strings, a colon and a comma. */
        private const val JSON_PAIR_OVERHEAD = 6

        private val EXTRA_KEY = Regex("^[a-z][a-z_]{0,31}$")
        private val RESERVED_KEYS = setOf("data", "recipient_isu", "from", "notification", "message_type", "collapse_key")

        /** Keys, loc-keys, `recipient_isu` and the keys FCM adds itself (`gcm.message_id`, `google.c.*`). */
        private const val APS_RESERVE = 512
    }
}
