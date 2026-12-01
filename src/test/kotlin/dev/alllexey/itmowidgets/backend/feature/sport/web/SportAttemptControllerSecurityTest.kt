package dev.alllexey.itmowidgets.backend.feature.sport.web

import dev.alllexey.itmowidgets.backend.feature.app.model.AppPlatform
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptReporter
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptService
import dev.alllexey.itmowidgets.backend.platform.error.NotFoundException
import dev.alllexey.itmowidgets.backend.platform.security.JwtAuthFilter
import dev.alllexey.itmowidgets.backend.platform.security.SecurityConfig
import jakarta.servlet.FilterChain
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.ArgumentMatchers.any
import org.mockito.Mockito.doAnswer
import org.mockito.Mockito.mockingDetails
import org.mockito.Mockito.verifyNoInteractions
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.webmvc.test.autoconfigure.WebMvcTest
import org.springframework.context.annotation.Import
import org.springframework.http.MediaType
import org.springframework.security.test.web.servlet.request.SecurityMockMvcRequestPostProcessors.user
import org.springframework.test.context.bean.override.mockito.MockitoBean
import org.springframework.test.web.servlet.MockMvc
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.post
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.jsonPath
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.status
import java.time.OffsetDateTime
import java.util.UUID
import kotlin.test.assertEquals

@WebMvcTest(SportAttemptController::class)
@Import(SecurityConfig::class)
class SportAttemptControllerSecurityTest @Autowired constructor(private val mockMvc: MockMvc) {
    @MockitoBean private lateinit var attempts: SportAttemptService

    @MockitoBean private lateinit var jwtAuthFilter: JwtAuthFilter

    private val body = """
        {"attempt":"sport-free:42:3","lessonId":9001,"outcome":"FULL","receivedAt":"2026-10-07T09:00:01+03:00",
         "startedAt":"2026-10-07T09:04:30+03:00","finishedAt":"2026-10-07T09:04:31+03:00"}
    """.trimIndent()

    @BeforeEach
    fun passRequestsThroughJwtFilterMock() {
        doAnswer { invocation ->
            invocation.getArgument<FilterChain>(2).doFilter(invocation.getArgument(0), invocation.getArgument(1))
            null
        }.`when`(jwtAuthFilter).doFilter(any(), any(), any())
    }

    @Test
    fun `rejects a report without authentication`() {
        mockMvc.perform(post("/api/sport/attempts/report").contentType(MediaType.APPLICATION_JSON).content(body))
            .andExpect(status().isUnauthorized)

        verifyNoInteractions(attempts)
    }

    @Test
    fun `hands the caller's report to the service with the app named by X-Client`() {
        val userId = UUID.randomUUID()
        val install = UUID.randomUUID()

        mockMvc.perform(
            post("/api/sport/attempts/report").with(user(userId.toString()))
                .header("X-Client", "kind=android; version=2.4.0; build=20400; install=$install")
                .header("X-App-Version", "2.3.0 (20300); ios; testflight")
                .contentType(MediaType.APPLICATION_JSON).content(body),
        ).andExpect(status().isOk)

        assertEquals(
            listOf(userId, request, SportAttemptReporter(install, AppPlatform.ANDROID, "2.4.0")),
            reportArguments(),
        )
    }

    @Test
    fun `an app without X-Client is named by X-App-Version and has no install`() {
        val userId = UUID.randomUUID()

        mockMvc.perform(
            post("/api/sport/attempts/report").with(user(userId.toString()))
                .header("X-App-Version", "2.3.0 (20300); ios; testflight")
                .contentType(MediaType.APPLICATION_JSON).content(body),
        ).andExpect(status().isOk)

        assertEquals(SportAttemptReporter(null, AppPlatform.IOS, "2.3.0"), reportArguments()[2])
    }

    @Test
    fun `an unknown or foreign attempt is 404 not_found`() {
        doAnswer { throw NotFoundException("Attempt not found") }.`when`(attempts)
            .report(any(UUID::class.java) ?: UUID(0, 0), any(SportAttemptReportRequest::class.java) ?: request, anyReporter())

        mockMvc.perform(
            post("/api/sport/attempts/report").with(user(UUID.randomUUID().toString()))
                .contentType(MediaType.APPLICATION_JSON).content(body),
        ).andExpect(status().isNotFound).andExpect(jsonPath("$.error.code").value("not_found"))
    }

    @Test
    fun `an unknown outcome is 400 invalid_request and reaches no service`() {
        mockMvc.perform(
            post("/api/sport/attempts/report").with(user(UUID.randomUUID().toString()))
                .contentType(MediaType.APPLICATION_JSON).content(body.replace("FULL", "MAYBE")),
        ).andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value("invalid_request"))

        verifyNoInteractions(attempts)
    }

    @Test
    fun `the priorities reach the service and an unknown one is 400 invalid_request`() {
        val userId = UUID.randomUUID()
        val withPriorities = body.replace("}", ""","priority":"NORMAL","originalPriority":"HIGH"}""")

        mockMvc.perform(
            post("/api/sport/attempts/report").with(user(userId.toString()))
                .contentType(MediaType.APPLICATION_JSON).content(withPriorities),
        ).andExpect(status().isOk)

        assertEquals(
            request.copy(priority = SportAttemptPriority.NORMAL, originalPriority = SportAttemptPriority.HIGH),
            reportArguments()[1],
        )
        for (bad in listOf(""""priority":"URGENT"""", """"originalPriority":"high"""")) {
            mockMvc.perform(
                post("/api/sport/attempts/report").with(user(userId.toString()))
                    .contentType(MediaType.APPLICATION_JSON).content(body.replace("}", ",$bad}")),
            ).andExpect(status().isBadRequest).andExpect(jsonPath("$.error.code").value("invalid_request"))
        }
    }

    private val request = SportAttemptReportRequest(
        "sport-free:42:3",
        9001,
        SportAttemptOutcome.FULL,
        null,
        OffsetDateTime.parse("2026-10-07T06:00:01Z"),
        OffsetDateTime.parse("2026-10-07T06:04:30Z"),
        OffsetDateTime.parse("2026-10-07T06:04:31Z"),
    )

    private fun anyReporter(): SportAttemptReporter = any(SportAttemptReporter::class.java) ?: SportAttemptReporter(null, null, null)

    private fun reportArguments(): List<Any?> =
        mockingDetails(attempts).invocations.single { it.method.name == "report" }.arguments.toList()
}
