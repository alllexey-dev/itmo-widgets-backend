package dev.alllexey.itmowidgets.backend.feature.push.service

import com.google.firebase.messaging.FirebaseMessagingException
import com.google.firebase.messaging.MessagingErrorCode
import dev.alllexey.itmowidgets.backend.feature.app.model.AppPlatform
import dev.alllexey.itmowidgets.backend.feature.clients.service.ClientActivityService
import dev.alllexey.itmowidgets.backend.feature.push.model.ClientVersion
import dev.alllexey.itmowidgets.backend.feature.push.model.Device
import dev.alllexey.itmowidgets.backend.feature.push.model.PushOutcome
import dev.alllexey.itmowidgets.backend.feature.push.persistence.DeviceRepository
import dev.alllexey.itmowidgets.backend.feature.push.web.FcmPayload
import dev.alllexey.itmowidgets.backend.feature.push.web.FcmTypedWrapper
import dev.alllexey.itmowidgets.backend.feature.push.web.RegisterDeviceRequest
import dev.alllexey.itmowidgets.backend.feature.users.service.UserService
import dev.alllexey.itmowidgets.backend.platform.error.SafeDiagnostics
import dev.alllexey.itmowidgets.backend.platform.metrics.DailyCounters
import org.slf4j.Logger
import org.slf4j.LoggerFactory
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Propagation
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.time.Instant
import java.util.UUID

@Service
@Transactional(propagation = Propagation.NOT_SUPPORTED)
class DeviceService(
    private val deviceRepository: DeviceRepository,
    private val fcmService: FcmService,
    private val userService: UserService,
    private val deviceDeliveryStore: DeviceDeliveryStore,
    private val clients: ClientActivityService,
    private val clock: Clock,
    counters: DailyCounters,
) {
    private val outcomes = counters.counter(PushOutcome.METRIC)

    companion object {
        private val logger: Logger = LoggerFactory.getLogger(DeviceService::class.java)
    }

    /**
     * Applies every field of [request] to the device of its token, also when the token is known: an iOS build that
     * registered against a Backend without these fields left an `ANDROID` row, and its next registration heals it.
     * A new token takes over the user's device of that platform without a token, created from its reports.
     * [clientVersion] is the request's `X-App-Version`, stored on this device; null keeps the device's last one.
     * [installId] (`X-Client` `install`) ties the device to its install: a new token of the same install takes its row
     * over, and the install is no longer signed out from elsewhere (`InstallInfo.signedOutAt`). Registering enrolls the
     * user (docs/contracts/connections.md#enrollment).
     */
    @Transactional
    fun registerOrUpdateDevice(
        userId: UUID,
        request: RegisterDeviceRequest,
        clientVersion: ClientVersion? = null,
        installId: UUID? = null,
    ) {
        val user = userService.findUserById(userId)
        val fcmToken = request.fcmToken.trim()
        val platform = request.platform ?: AppPlatform.ANDROID
        val now = clock.instant()
        userService.enroll(userId, null)

        val existingDevice = deviceRepository.findByFcmToken(fcmToken)
            ?: installId?.let { deviceRepository.findByInstall(userId, it).firstOrNull() }
            ?: deviceRepository.findByUserIdAndPlatformAndFcmTokenIsNull(userId, platform)
        val device = if (existingDevice != null) {
            logger.info("Updating existing device for user {}", user.isu)
            existingDevice.user = user
            existingDevice.deviceName = request.deviceName
            existingDevice.lastLogin = now
            existingDevice
        } else {
            logger.info("Registering new device for user {}", user.id)
            Device(user = user, fcmToken = fcmToken, deviceName = request.deviceName, lastLogin = now)
        }
        device.usePushToken(fcmToken)
        if (installId != null) device.installId = installId
        device.platform = platform
        device.alertsAllowed = request.alertsAllowed ?: true
        // Absent keeps the stored name: a build reported through the header must never lose its version.
        request.appVersion
            ?.takeIf { it.isNotBlank() && it.length <= ClientVersion.MAX_VERSION_LENGTH }
            ?.let { device.appVersion = it }
        if (clientVersion != null) device.reportClientVersion(clientVersion, now)
        deviceRepository.save(device)
        if (installId != null) clients.clearPushSignedOut(userId, installId)
    }

    /**
     * Removes only a device owned by the authenticated user.
     *
     * Missing and foreign tokens are treated identically so the endpoint cannot
     * be used to discover another user's FCM registrations.
     */
    @Transactional
    fun unregisterDevice(userId: UUID, fcmToken: String) {
        val normalizedToken = fcmToken.trim()
        if (normalizedToken.isEmpty()) return

        val device = deviceRepository.findByFcmToken(normalizedToken) ?: return
        if (device.user.id != userId) return

        deviceRepository.delete(device)
    }

    /** The user's devices by the install that registered them. */
    @Transactional(readOnly = true)
    fun devicesByInstall(userId: UUID): Map<UUID, Device> = deviceRepository.findWithInstall(userId)
        .groupBy { checkNotNull(it.installId) }
        .mapValues { (_, devices) -> devices.maxBy { it.lastLogin } }

    /** The latest registration of any of the user's devices; null without a device. */
    @Transactional(readOnly = true)
    fun lastLogin(userId: UUID): Instant? = deviceRepository.findLastLogin(userId)

    /** [lastLogin] of every user with a device, in one query. */
    @Transactional(readOnly = true)
    fun lastLoginByUser(): Map<UUID, Instant> = deviceRepository.findLastLoginByUser().associate { it.userId to it.lastLogin }

    /** Drops the push registration of the user's [installId]; returns the rows removed. */
    @Transactional
    fun unregisterInstall(userId: UUID, installId: UUID): Int = deviceRepository.deleteByInstall(userId, installId)

    /** [extraData] are top-level data keys next to `recipient_isu`, outside the `{type, payload}` envelope. */
    fun sendDataMessageToUser(
        userId: UUID,
        data: FcmPayload,
        expiresAt: Instant,
        alert: PushAlert,
        extraData: Map<String, String> = emptyMap(),
    ) {
        sendDataMessageToUser(userId, FcmTypedWrapper(data.getType(), data), expiresAt, alert, extraData)
    }

    /** A payload of another feature that is no [FcmPayload]: [type] goes into the envelope next to it. */
    fun sendTypedMessageToUser(userId: UUID, type: String, payload: Any, expiresAt: Instant, alert: PushAlert) {
        sendDataMessageToUser(userId, FcmTypedWrapper<Any?>(type, payload), expiresAt, alert)
    }

    /**
     * [expiresAt] is when the message stops being actionable; devices offline until then never get it. `IOS` devices
     * get [alert] with the same `data`; without an alert they get the Android data message. Each device's outcome is
     * counted per `type` ([PushOutcome]).
     */
    fun <T> sendDataMessageToUser(
        userId: UUID,
        data: FcmTypedWrapper<T?>,
        expiresAt: Instant,
        alert: PushAlert? = null,
        extraData: Map<String, String> = emptyMap(),
    ) {
        val targets = deviceDeliveryStore.targetsFor(userId)
        if (targets.isEmpty()) {
            logger.warn("User {} has no registered devices to send notification to", userId)
            outcomes.increment(data.type, PushOutcome.NO_DEVICE.name)
            return
        }

        val invalidTargets = mutableListOf<DeviceDeliveryTarget>()
        targets.forEach { target ->
            try {
                if (alert != null && target.platform == AppPlatform.IOS) {
                    fcmService.sendAlertMessage(target.fcmToken, data, target.recipientIsu, expiresAt, alert, extraData)
                } else {
                    fcmService.sendDataMessage(target.fcmToken, data, target.recipientIsu, expiresAt, extraData)
                }
                outcomes.increment(data.type, PushOutcome.SENT.name)
            } catch (error: Exception) {
                if (error is FirebaseMessagingException && error.messagingErrorCode == MessagingErrorCode.UNREGISTERED) {
                    invalidTargets.add(target)
                    outcomes.increment(data.type, PushOutcome.TOKEN_GONE.name)
                } else {
                    logger.warn("Failed to send notification to device {}: {}", target.deviceId, SafeDiagnostics.describe(error), error)
                    outcomes.increment(data.type, PushOutcome.FAILED.name)
                }
            }
        }

        invalidTargets.forEach { target ->
            try {
                deviceDeliveryStore.removeIfTokenMatches(target)
            } catch (error: Exception) {
                logger.warn(
                    "Failed to remove invalid registration for device {}: {}",
                    target.deviceId,
                    SafeDiagnostics.describe(error),
                    error,
                )
            }
        }
    }
}
