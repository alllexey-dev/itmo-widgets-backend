package dev.alllexey.itmowidgets.backend.feature.sport.web

import dev.alllexey.itmowidgets.backend.feature.app.model.AppPlatform
import dev.alllexey.itmowidgets.backend.feature.clients.model.ClientHeader
import dev.alllexey.itmowidgets.backend.feature.clients.model.ClientKind
import dev.alllexey.itmowidgets.backend.feature.push.model.ClientVersion
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptReporter
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptService
import dev.alllexey.itmowidgets.backend.platform.error.ApiResponse
import dev.alllexey.itmowidgets.backend.platform.security.UserDetailsServiceImpl.Companion.uuid
import jakarta.servlet.http.HttpServletRequest
import org.springframework.security.core.Authentication
import org.springframework.web.bind.annotation.PostMapping
import org.springframework.web.bind.annotation.RequestBody
import org.springframework.web.bind.annotation.RequestMapping
import org.springframework.web.bind.annotation.RestController

/** What devices report about sport attempts; the app's ITMO.ID bearer only (docs/contracts/sport-automation.md). */
@RestController
@RequestMapping("/api/sport/attempts")
class SportAttemptController(private val attempts: SportAttemptService) {

    /** Stored once per attempt and install; a repeat answers the same. Unknown and foreign attempts are 404. */
    @PostMapping("/report")
    fun reportSportAttempt(
        @RequestBody request: SportAttemptReportRequest,
        authentication: Authentication,
        http: HttpServletRequest,
    ): ApiResponse<String> {
        attempts.report(authentication.uuid(), request, reporter(http))
        return ApiResponse.success("Report recorded")
    }

    /** The app's `X-Client` when it names an app, else its `X-App-Version`; only `X-Client` names the install. */
    private fun reporter(http: HttpServletRequest): SportAttemptReporter {
        val client = ClientHeader.parse(http.getHeader(ClientHeader.HEADER))?.takeIf { it.kind.isApp }
        if (client != null) {
            val platform = if (client.kind == ClientKind.IOS) AppPlatform.IOS else AppPlatform.ANDROID
            return SportAttemptReporter(client.install, platform, client.version)
        }
        val version = ClientVersion.parse(http.getHeader(ClientVersion.HEADER))
        return SportAttemptReporter(null, version?.platform, version?.version)
    }
}
