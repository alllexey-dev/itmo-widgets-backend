package dev.alllexey.itmowidgets.backend.platform

import com.auth0.jwt.JWT
import com.auth0.jwt.algorithms.Algorithm
import com.google.firebase.FirebaseApp
import com.google.firebase.messaging.FirebaseMessaging
import com.sun.net.httpserver.HttpServer
import dev.alllexey.itmowidgets.backend.Application
import dev.alllexey.itmowidgets.backend.feature.activity.model.ActivityCalendar
import dev.alllexey.itmowidgets.backend.feature.credentials.service.ServiceCredentialStore
import dev.alllexey.itmowidgets.backend.feature.reviews.service.AiSummaryConfig
import dev.alllexey.itmowidgets.backend.feature.reviews.service.GeminiClient
import dev.alllexey.itmowidgets.backend.feature.reviews.service.IsuClient
import dev.alllexey.itmowidgets.backend.feature.social.service.FriendService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportUpdateService
import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility
import dev.alllexey.itmowidgets.backend.feature.users.service.UserRegistrationService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserService
import dev.alllexey.itmowidgets.backend.feature.users.web.UserPrivacyUpdate
import dev.alllexey.itmowidgets.backend.platform.migration.MigrationScripts
import dev.alllexey.itmowidgets.backend.platform.security.ClientCookie
import dev.alllexey.itmowidgets.backend.platform.security.ItmoJwtVerifier
import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.request.forms.FormDataContent
import io.ktor.http.HttpHeaders
import io.ktor.http.headersOf
import jakarta.persistence.EntityManagerFactory
import org.flywaydb.core.Flyway
import org.hibernate.tool.schema.spi.SchemaManagementException
import org.junit.jupiter.api.Test
import org.mockito.ArgumentMatchers.any
import org.mockito.ArgumentMatchers.anyString
import org.mockito.Mockito.doAnswer
import org.mockito.Mockito.doReturn
import org.mockito.Mockito.mock
import org.mockito.Mockito.never
import org.mockito.Mockito.verify
import org.mockito.Mockito.verifyNoInteractions
import org.springframework.beans.factory.config.BeanFactoryPostProcessor
import org.springframework.beans.factory.support.DefaultListableBeanFactory
import org.springframework.beans.factory.support.RootBeanDefinition
import org.springframework.boot.SpringApplication
import org.springframework.boot.WebApplicationType
import org.springframework.boot.context.TypeExcludeFilter
import org.springframework.boot.web.server.servlet.context.ServletWebServerApplicationContext
import org.springframework.context.ApplicationContextInitializer
import org.springframework.context.ConfigurableApplicationContext
import org.springframework.core.env.MapPropertySource
import org.springframework.core.type.classreading.MetadataReader
import org.springframework.core.type.classreading.MetadataReaderFactory
import org.springframework.jdbc.core.JdbcTemplate
import org.springframework.jdbc.datasource.DriverManagerDataSource
import org.springframework.orm.jpa.support.OpenEntityManagerInViewInterceptor
import org.springframework.scheduling.TaskScheduler
import org.springframework.scheduling.Trigger
import org.springframework.scheduling.support.CronTrigger
import org.springframework.transaction.support.TransactionSynchronizationManager
import tools.jackson.databind.JsonNode
import tools.jackson.databind.ObjectMapper
import java.io.IOException
import java.math.BigInteger
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.URI
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpResponse
import java.security.KeyPairGenerator
import java.security.MessageDigest
import java.security.interfaces.RSAPrivateKey
import java.security.interfaces.RSAPublicKey
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.LocalDateTime
import java.time.OffsetDateTime
import java.time.ZoneId
import java.util.Base64
import java.util.HexFormat
import java.util.UUID
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.atomic.AtomicInteger
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertTrue

/** Full production application contexts; only external clients and wall-clock scheduling are replaced. */
class BackendStartupTest {
    @Test
    fun `full startup and restart preserve migrated schema rotated tokens and owner settings`() {
        val schema = newSchema()
        val firstFakes = ExternalFakes()
        lateinit var ownerId: UUID
        lateinit var firstHistory: List<MigrationStamp>
        start(schema, firstFakes).use { context ->
            assertHealthyHttp(context)
            // Off: controllers render detached entities, so a lazy read outside a service fails instead of opening a session.
            assertTrue(context.getBeansOfType(OpenEntityManagerInViewInterceptor::class.java).isEmpty())
            assertSchema(context, schema)
            assertCatalog(context)
            assertRefreshOutcomes(context, RefreshOutcome("SUCCESS", received = 1, added = 1))
            assertEquals(1, firstFakes.scheduleRequests.get())
            // The seed has no access token yet, so the first MyITMO request refreshes it once.
            assertEquals(listOf(BOOTSTRAP), firstFakes.refreshTokens)
            assertRotatedTokens(context)
            assertCredential(context, "MY_ITMO_REFRESH_TOKEN", "synthetic-rotated-refresh", "ROTATION")
            assertCredential(context, "ISU_KEYCLOAK_IDENTITY", null, null)
            // Disabled AI summaries start without a model, a proxy or a key.
            val summaries = context.getBean(AiSummaryConfig::class.java)
            assertFalse(summaries.enabled)
            assertEquals("", summaries.model)
            assertEquals("", summaries.proxyHost)
            assertCredential(context, "GEMINI_API_KEY", null, null)
            // Without a seeded cookie the startup check neither logs in nor needs the network.
            verifyNoInteractions(firstFakes.isu)

            val owner = context.getBean(UserRegistrationService::class.java).findOrCreateByIsu(OWNER_ISU)
            ownerId = owner.id
            context.getBean(UserService::class.java).updatePrivacySettings(
                owner,
                UserPrivacyUpdate(SharingVisibility.NOBODY, SharingVisibility.ALL, SharingVisibility.ALL),
            )
            context.getBean(JdbcTemplate::class.java).update(
                "UPDATE user_settings SET auto_sign_limit = 7 WHERE user_id = ?",
                ownerId,
            )
            firstHistory = history(context.getBean(JdbcTemplate::class.java))
            assertEquals(MigrationScripts.versions.map { it.version }, firstHistory.map { it.version })
            assertIdleReviewsSync(context)
            // A lease left by a crashed run must not survive the restart below.
            context.getBean(JdbcTemplate::class.java).update("UPDATE external_review_sync_state SET running_since = now()")
            firstFakes.assertNoExternalDelivery()
        }

        // New beans and connections, but the same disposable database schema and stale bootstrap seed.
        val restartedFakes = ExternalFakes()
        start(schema, restartedFakes).use { context ->
            assertHealthyHttp(context)
            assertSchema(context, schema)
            assertCatalog(context)
            assertEquals(firstHistory, history(context.getBean(JdbcTemplate::class.java)))
            assertRotatedTokens(context)
            assertCredential(context, "MY_ITMO_REFRESH_TOKEN", "synthetic-rotated-refresh", "ROTATION")
            val owner = context.getBean(UserRegistrationService::class.java).findOrCreateByIsu(OWNER_ISU)
            assertEquals(ownerId, owner.id)
            assertEquals(ownerId, owner.settings.userId)
            assertEquals(SharingVisibility.NOBODY, owner.settings.scheduleVisibility)
            assertEquals(SharingVisibility.ALL, owner.settings.sportVisibility)
            assertEquals(7, owner.settings.autoSignLimit)
            assertIdleReviewsSync(context)
            assertRefreshOutcomes(
                context,
                RefreshOutcome("SUCCESS", received = 1, added = 1),
                RefreshOutcome("SUCCESS", received = 1, added = 0),
            )
            assertEquals(1, restartedFakes.scheduleRequests.get())
            assertEquals(emptyList(), restartedFakes.refreshTokens)
            restartedFakes.assertNoExternalDelivery()
        }
    }

    @Test
    fun `upstream unavailability leaves HTTP available and an actual scheduled retry recovers`() {
        val fakes = ExternalFakes().apply { available = false }
        start(newSchema(), fakes).use { context ->
            assertHealthyHttp(context)
            val jdbc = context.getBean(JdbcTemplate::class.java)
            assertEquals(0L, jdbc.queryForObject("SELECT count(*) FROM sport_lessons", Long::class.java))
            assertRefreshOutcomes(context, RefreshOutcome("FAILED", received = 0, added = 0, category = "NETWORK"))
            assertEquals(1, fakes.scheduleRequests.get())
            assertRotatedTokens(context)

            fakes.available = true
            // Invoke the runnables registered by @Scheduled, without a timer, sleep, or private method access.
            fakes.runScheduled("checkOtherUpdates")
            fakes.runScheduled("checkLessonUpdates")

            assertHealthyHttp(context)
            assertCatalog(context)
            assertRefreshOutcomes(
                context,
                RefreshOutcome("FAILED", received = 0, added = 0, category = "NETWORK"),
                RefreshOutcome("SUCCESS", received = 1, added = 1),
            )
            assertEquals(2, fakes.scheduleRequests.get())
            assertRotatedTokens(context)
            assertEquals(listOf(BOOTSTRAP), fakes.refreshTokens)
            fakes.assertNoExternalDelivery()
        }
    }

    @Test
    fun `bearer request authenticates through the real verifier and the servlet security chain`() {
        SyntheticJwks().use { jwks ->
            start(newSchema(), ExternalFakes(), jwks).use { context ->
                val anonymous = get(context, "/api/users/me/privacy", bearer = null)
                assertEquals(401, anonymous.statusCode())
                assertEquals(
                    "unauthorized",
                    context.getBean(ObjectMapper::class.java).readTree(anonymous.body()).get("error").get("code").asString(),
                )

                val jdbc = context.getBean(JdbcTemplate::class.java)
                fun users() = jdbc.queryForObject("SELECT count(*) FROM users WHERE isu = ?", Long::class.java, OWNER_ISU)
                val notEnrolled = get(context, "/api/users/me/privacy", bearer = jwks.token(OWNER_ISU))
                assertEquals(403, notEnrolled.statusCode())
                assertEquals(
                    "not_enrolled",
                    context.getBean(ObjectMapper::class.java).readTree(notEnrolled.body()).get("error").get("code").asString(),
                )
                assertEquals(0L, users(), "The first bearer request creates no user")
                assertEquals(200, send(context, "PUT", "/api/users/me/consent", """{"version":1}""", jwks.token(OWNER_ISU)).statusCode())

                val response = get(context, "/api/users/me/privacy", bearer = jwks.token(OWNER_ISU))
                assertEquals(200, response.statusCode())
                val body = context.getBean(ObjectMapper::class.java).readTree(response.body())
                assertTrue(body.get("success").asBoolean())
                assertEquals(
                    setOf("scheduleVisibility", "sportVisibility", "friendsVisibility", "birthdayVisibility"),
                    body.get("data").propertyNames().toSet(),
                )
                assertEquals(1L, users())
                assertEquals(
                    1,
                    jdbc.queryForObject("SELECT consent_version FROM users WHERE isu = ?", Int::class.java, OWNER_ISU),
                )

                val forged = get(context, "/api/users/me/privacy", bearer = SyntheticJwks().use { it.token(OWNER_ISU) })
                assertEquals(401, forged.statusCode())
            }
        }
    }

    @Test
    fun `only access tokens of the app's ITMO_ID client authenticate, on admin routes too`() {
        SyntheticJwks().use { jwks ->
            start(newSchema(), ExternalFakes(), jwks).use { context ->
                val owner = enrolled(context, OWNER_ISU)
                context.getBean(JdbcTemplate::class.java)
                    .update("INSERT INTO user_roles (user_id, role, granted_at) VALUES (?, 'ADMIN', now())", owner)
                val routes = listOf("/api/users/me/privacy", "/api/admin/dashboard")

                for (route in routes) assertEquals(200, get(context, route, bearer = jwks.token(OWNER_ISU)).statusCode(), route)
                val rejected = mapOf(
                    "another ITMO.ID client" to jwks.token(OWNER_ISU, azp = "synthetic-other-client"),
                    "no client" to jwks.token(OWNER_ISU, azp = null),
                    "an ID token" to jwks.token(OWNER_ISU, typ = "ID"),
                    "no token type" to jwks.token(OWNER_ISU, typ = null),
                )
                for ((what, token) in rejected) {
                    for (route in routes) assertEquals(401, get(context, route, bearer = token).statusCode(), "$what on $route")
                }
            }
        }
    }

    @Test
    fun `a request body over the cap is refused, declared or chunked, and a normal sync passes`() {
        SyntheticJwks().use { jwks ->
            start(newSchema(), ExternalFakes(), jwks).use { context ->
                enrolled(context, OWNER_ISU)
                val token = jwks.token(OWNER_ISU)
                val sync = """{"from":"2026-09-21","to":"2026-09-21","lessons":[]}"""
                // An unknown property is skipped, so only the size can refuse this body.
                val oversized = """{"from":"2026-09-21","to":"2026-09-21","lessons":[],"padding":"${"x".repeat(3 shl 20)}"}"""
                val mapper = context.getBean(ObjectMapper::class.java)
                fun code(response: HttpResponse<String>) = mapper.readTree(response.body()).get("error").get("code").asString()

                assertEquals(200, post(context, SYNC, sync, token).statusCode())
                val declared = post(context, SYNC, oversized, token)
                assertEquals(413, declared.statusCode())
                assertEquals("invalid_request", code(declared))
                assertEquals(413, post(context, SYNC, oversized, bearer = null).statusCode(), "Refused before authentication")
                val chunked = post(context, SYNC, oversized, token, chunked = true)
                assertEquals(400, chunked.statusCode())
                assertEquals("invalid_request", code(chunked))
                assertEquals(200, post(context, SYNC, sync, token, chunked = true).statusCode())
            }
        }
    }

    @Test
    fun `the servlet filter chain records the X-App-Version of a bearer request on the caller's device`() {
        SyntheticJwks().use { jwks ->
            start(newSchema(), ExternalFakes(), jwks).use { context ->
                enrolled(context, OWNER_ISU)
                val token = jwks.token(OWNER_ISU)
                assertEquals(200, get(context, "/api/users/me/privacy", bearer = token).statusCode())
                val jdbc = context.getBean(JdbcTemplate::class.java)
                val owner = jdbc.queryForObject("SELECT id FROM users WHERE isu = ?", UUID::class.java, OWNER_ISU)
                jdbc.update(
                    "INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login) VALUES (?, ?, ?, ?, ?)",
                    UUID.randomUUID(),
                    owner,
                    "synthetic-startup-token",
                    "Synthetic phone",
                    OffsetDateTime.parse("2026-10-01T09:00:00Z"),
                )
                val header = "2.3.0-beta.1 (20291); android; github"
                fun reported() = jdbc.queryForList(
                    "SELECT app_version, app_build, app_platform, app_distribution FROM push_devices WHERE user_id = ?",
                    owner,
                ).single().values.toList()

                assertEquals(401, get(context, "/api/users/me/privacy", bearer = null, appVersion = header).statusCode())
                assertEquals(listOf<Any?>(null, null, null, null), reported())

                assertEquals(200, get(context, "/api/users/me/privacy", bearer = token, appVersion = header).statusCode())
                assertEquals(listOf<Any?>("2.3.0-beta.1", 20291, "ANDROID", "github"), reported())
            }
        }
    }

    @Test
    fun `the servlet filter chain counts every answer by route group, the security chain's and the body limit's too`() {
        val schema = newSchema()
        SyntheticJwks().use { jwks ->
            start(schema, ExternalFakes(), jwks).use { context ->
                enrolled(context, OWNER_ISU)
                val oversized = """{"padding":"${"x".repeat(3 shl 20)}"}"""
                assertEquals(200, get(context, "/api/users/me/privacy", bearer = jwks.token(OWNER_ISU)).statusCode())
                assertEquals(401, get(context, "/api/users/me/privacy", bearer = null).statusCode())
                assertEquals(413, post(context, SYNC, oversized, bearer = null).statusCode())
                assertEquals(401, get(context, "/api/nowhere/$OWNER_ISU", bearer = null).statusCode())
            }
        }
        // Closing the context flushed the counts.
        assertEquals(
            listOf(listOf<Any>("other", "4xx", 1L), listOf("schedule", "4xx", 1L), listOf("users", "2xx", 1L), listOf("users", "4xx", 1L)),
            isolatedJdbc(schema).queryForList(
                "SELECT dim1, dim2, CAST(sum(value) AS bigint) AS value FROM stats_daily WHERE metric = 'http' GROUP BY 1, 2 ORDER BY 1, 2",
            ).map { it.values.toList() },
        )
        assertEquals(
            4L,
            isolatedJdbc(schema).queryForObject("SELECT sum(value) FROM stats_daily WHERE metric = 'http_ms'", Long::class.java),
        )
    }

    @Test
    fun `the servlet filter chain records the activity week of an authenticated request without X-Client`() {
        SyntheticJwks().use { jwks ->
            start(newSchema(), ExternalFakes(), jwks).use { context ->
                val jdbc = context.getBean(JdbcTemplate::class.java)
                fun weeks() = jdbc.queryForList("SELECT user_id, week_start FROM stats_user_active_weeks")

                assertEquals(401, get(context, "/api/users/me/privacy", bearer = null).statusCode())
                assertEquals(403, get(context, "/api/users/me/privacy", bearer = jwks.token(OWNER_ISU)).statusCode())
                assertTrue(weeks().isEmpty(), "Rejected requests record nothing")

                val owner = enrolled(context, OWNER_ISU)
                repeat(2) { assertEquals(200, get(context, "/api/users/me/privacy", bearer = jwks.token(OWNER_ISU)).statusCode()) }
                val week = ActivityCalendar.weekOf(context.getBean(Clock::class.java).instant())
                assertEquals(listOf(mapOf<String, Any>("user_id" to owner, "week_start" to java.sql.Date.valueOf(week))), weeks())
            }
        }
    }

    @Test
    fun `profile routes render stored groups and faculties without open-in-view`() {
        SyntheticJwks().use { jwks ->
            start(newSchema(), ExternalFakes(), jwks).use { context ->
                val owner = enrolled(context, OWNER_ISU)
                val friend = enrolled(context, FRIEND_ISU)
                val jdbc = context.getBean(JdbcTemplate::class.java)
                jdbc.update("INSERT INTO qualifications (code, name) VALUES ($OWNER_ISU, 'Synthetic')")
                jdbc.update("INSERT INTO faculties (id, name, short_name) VALUES ($OWNER_ISU, 'Synthetic faculty', 'SYN')")
                for ((user, group) in listOf(owner to "K3221", friend to "K3222")) {
                    val id = UUID.randomUUID()
                    jdbc.update(
                        "INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES (?, ?, 3, $OWNER_ISU, $OWNER_ISU)",
                        id,
                        group,
                    )
                    jdbc.update("INSERT INTO user_study_groups (user_id, group_id) VALUES (?, ?)", user, id)
                }
                context.getBean(FriendService::class.java).run {
                    sendRequest(OWNER_ISU, FRIEND_ISU)
                    acceptRequest(FRIEND_ISU, OWNER_ISU)
                }
                val session = webConnection(context, owner)
                val mapper = context.getBean(ObjectMapper::class.java)
                fun data(response: HttpResponse<String>): JsonNode {
                    assertEquals(200, response.statusCode(), response.body())
                    return mapper.readTree(response.body()).get("data")
                }
                fun assertGroup(name: String, user: JsonNode) {
                    val group = user.get("groups").single()
                    assertEquals(name, group.get("name").asString())
                    assertEquals("SYN", group.get("facultyShortName").asString())
                }
                val token = jwks.token(OWNER_ISU)

                val friends = data(get(context, "/api/friends", bearer = token))
                assertEquals(FRIEND_ISU, friends.single().get("user").get("isu").asInt())
                assertGroup("K3222", friends.single().get("user"))
                assertGroup("K3221", data(get(context, "/api/users/me/data", bearer = token)))
                assertGroup("K3221", data(get(context, "/api/users/me/data", bearer = null, cookie = "${ClientCookie.NAME}=$session")))
                assertEquals(
                    OWNER_ISU,
                    data(get(context, "/api/client/me", bearer = null, cookie = "${ClientCookie.NAME}=$session")).get("isu").asInt(),
                )
            }
        }
    }

    @Test
    fun `schema validation failure remains fatal before sport fallback can hide it`() {
        val schema = newSchema()
        start(schema, ExternalFakes()).use { assertSchema(it, schema) }
        val jdbc = isolatedJdbc(schema)
        val previousHistory = history(jdbc)
        jdbc.execute("ALTER TABLE users DROP COLUMN name")
        val fakes = ExternalFakes().apply { available = false }

        val error = assertFailsWith<Exception> { start(schema, fakes).use { } }

        assertTrue(
            generateSequence<Throwable>(error) { it.cause }.take(20)
                .any { it is SchemaManagementException },
            "Hibernate validation must stop the full application",
        )
        assertEquals(0, fakes.apiRequests.get())
        assertEquals(previousHistory, history(jdbc))
        assertEquals(
            0L,
            jdbc.queryForObject(
                "SELECT count(*) FROM information_schema.columns WHERE table_schema = ? AND table_name = 'users' AND column_name = 'name'",
                Long::class.java,
                schema,
            ),
        )
        fakes.assertNoExternalDelivery()
    }

    /** [jwks] keeps the real [ItmoJwtVerifier], pointed at a loopback key set; without it the verifier is a mock. */
    private fun start(schema: String, fakes: ExternalFakes, jwks: SyntheticJwks? = null): ConfigurableApplicationContext {
        val postgres = PostgreSqlTestDatabase.container
        val app = SpringApplication(Application::class.java)
        app.setWebApplicationType(WebApplicationType.SERVLET)
        app.setRegisterShutdownHook(false)
        app.setLogStartupInfo(false)
        app.addInitializers(
            ApplicationContextInitializer<ConfigurableApplicationContext> { context ->
                // Defaults are too weak: application.properties and inherited environment must never select a server DB.
                context.environment.propertySources.addFirst(
                    MapPropertySource(
                        "isolated-startup-fixture",
                        mapOf(
                            "spring.datasource.url" to schemaUrl(schema),
                            "spring.datasource.username" to postgres.username,
                            "spring.datasource.password" to postgres.password,
                            "spring.datasource.hikari.jdbc-url" to schemaUrl(schema),
                            "spring.datasource.hikari.username" to postgres.username,
                            "spring.datasource.hikari.password" to postgres.password,
                            "spring.flyway.url" to schemaUrl(schema),
                            "spring.flyway.user" to postgres.username,
                            "spring.flyway.password" to postgres.password,
                            "spring.flyway.schemas" to schema,
                            "spring.flyway.default-schema" to schema,
                            "spring.jpa.properties.hibernate.default_schema" to schema,
                            "server.address" to "127.0.0.1",
                            "server.port" to "0",
                            "spring.main.banner-mode" to "off",
                            "firebase.key.path" to "/unused-startup-test-key",
                            "itmowidgets.my-itmo.refresh-token" to BOOTSTRAP,
                            "itmowidgets.app.version" to "2.3",
                            "itmowidgets.app.min-version" to "2.1",
                            "itmowidgets.app.note" to "",
                        ) + jwks?.properties().orEmpty(),
                    ),
                )
                context.beanFactory.registerSingleton("startupFixtureClassFilter", FixtureClassFilter())
                // Regular BFPP runs after configuration parsing, before any normal singleton/listener is created.
                context.addBeanFactoryPostProcessor(
                    BeanFactoryPostProcessor { beanFactory ->
                        val registry = beanFactory as DefaultListableBeanFactory
                        replaceBean(registry, "initializeFirebase", FirebaseApp::class.java, fakes.firebaseApp)
                        replaceBean(registry, "firebaseMessaging", FirebaseMessaging::class.java, fakes.messaging)
                        if (jwks == null) replaceBean(registry, "itmoJwtVerifier", ItmoJwtVerifier::class.java, fakes.verifier)
                        replaceBean(registry, "clock", Clock::class.java, CLOCK)
                        replaceBean(registry, "taskScheduler", TaskScheduler::class.java, fakes.scheduler)
                        replaceBean(registry, "httpIsuClient", IsuClient::class.java, fakes.isu)
                        replaceBean(registry, "httpGeminiClient", GeminiClient::class.java, fakes.gemini)
                        replaceBean(registry, "myItmoEngine", HttpClientEngine::class.java, fakes.myItmo)
                    },
                )
            },
        )
        return app.run()
    }

    private fun <T : Any> replaceBean(factory: DefaultListableBeanFactory, name: String, type: Class<T>, value: T) {
        if (factory.containsBeanDefinition(name)) factory.removeBeanDefinition(name)
        factory.registerBeanDefinition(name, RootBeanDefinition(type).apply { instanceSupplier = java.util.function.Supplier { value } })
    }

    private fun assertHealthyHttp(context: ConfigurableApplicationContext) {
        val port = (context as ServletWebServerApplicationContext).webServer!!.port
        val client = HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(5)).build()
        val mapper = context.getBean(ObjectMapper::class.java)
        for (path in listOf("version", "version-info")) {
            val request = HttpRequest.newBuilder(URI("http://127.0.0.1:$port/api/app/$path"))
                .timeout(Duration.ofSeconds(5)).GET().build()
            val response = client.send(request, HttpResponse.BodyHandlers.ofString())
            assertEquals(200, response.statusCode())
            val body = mapper.readTree(response.body())
            assertTrue(body.get("success").asBoolean())
            if (path == "version") {
                assertEquals("2.3", body.get("data").asString())
            } else {
                assertEquals("2.1", body.get("data").get("minVersion").asString())
                assertEquals("2.3", body.get("data").get("latestVersion").asString())
                assertEquals("", body.get("data").get("note").asString())
            }
        }
    }

    private fun get(
        context: ConfigurableApplicationContext,
        path: String,
        bearer: String?,
        appVersion: String? = null,
        cookie: String? = null,
    ): HttpResponse<String> {
        val port = (context as ServletWebServerApplicationContext).webServer!!.port
        val request = HttpRequest.newBuilder(URI("http://127.0.0.1:$port$path")).timeout(Duration.ofSeconds(5)).GET()
            .apply { if (bearer != null) header("Authorization", "Bearer $bearer") }
            .apply { if (appVersion != null) header("X-App-Version", appVersion) }
            .apply { if (cookie != null) header("Cookie", cookie) }
            .build()
        val client = HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(5)).build()
        return client.send(request, HttpResponse.BodyHandlers.ofString())
    }

    /** A registered user who turned the services on, as every user before V25 is. */
    private fun enrolled(context: ConfigurableApplicationContext, isu: Int): UUID {
        val id = context.getBean(UserRegistrationService::class.java).findOrCreateByIsu(isu).id
        context.getBean(JdbcTemplate::class.java).update("UPDATE users SET enrolled_at = now() WHERE id = ?", id)
        return id
    }

    /** A claimed web connection of [owner]; returns its cookie token. */
    private fun webConnection(context: ConfigurableApplicationContext, owner: UUID): String {
        val token = "iwc_" + "w".repeat(43)
        val hash = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(token.toByteArray()))
        context.getBean(JdbcTemplate::class.java).update(
            "INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at) " +
                "VALUES (?, ?, 'WEB', 'Synthetic browser', 'user', ?, now(), now())",
            UUID.randomUUID(),
            owner,
            hash,
        )
        return token
    }

    private fun send(
        context: ConfigurableApplicationContext,
        method: String,
        path: String,
        body: String,
        bearer: String,
    ): HttpResponse<String> {
        val port = (context as ServletWebServerApplicationContext).webServer!!.port
        val request = HttpRequest.newBuilder(URI("http://127.0.0.1:$port$path")).timeout(Duration.ofSeconds(10))
            .header("Content-Type", "application/json").header("Authorization", "Bearer $bearer")
            .method(method, HttpRequest.BodyPublishers.ofString(body))
            .build()
        return HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(5)).build().send(request, HttpResponse.BodyHandlers.ofString())
    }

    private fun post(
        context: ConfigurableApplicationContext,
        path: String,
        body: String,
        bearer: String?,
        chunked: Boolean = false,
    ): HttpResponse<String> {
        val port = (context as ServletWebServerApplicationContext).webServer!!.port
        val bytes = body.toByteArray()
        // A publisher without a known length makes the client send the body chunked.
        val publisher = if (chunked) {
            HttpRequest.BodyPublishers.ofInputStream { bytes.inputStream() }
        } else {
            HttpRequest.BodyPublishers.ofByteArray(bytes)
        }
        val request = HttpRequest.newBuilder(URI("http://127.0.0.1:$port$path")).timeout(Duration.ofSeconds(10))
            .header("Content-Type", "application/json").POST(publisher)
            .apply { if (bearer != null) header("Authorization", "Bearer $bearer") }
            .build()
        val client = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1).connectTimeout(Duration.ofSeconds(5)).build()
        return client.send(request, HttpResponse.BodyHandlers.ofString())
    }

    private fun assertSchema(context: ConfigurableApplicationContext, schema: String) {
        val flyway = context.getBean(Flyway::class.java)
        assertEquals(MigrationScripts.latest, flyway.info().current().version.toString())
        assertFalse(flyway.configuration.isBaselineOnMigrate)
        assertTrue(flyway.configuration.isCleanDisabled)
        assertTrue(flyway.configuration.isValidateOnMigrate)
        assertEquals("validate", context.getBean(EntityManagerFactory::class.java).properties["hibernate.hbm2ddl.auto"])
        assertEquals(schema, context.getBean(JdbcTemplate::class.java).queryForObject("SELECT current_schema()", String::class.java))
    }

    private fun assertCatalog(context: ConfigurableApplicationContext) {
        val jdbc = context.getBean(JdbcTemplate::class.java)
        assertEquals(1L, jdbc.queryForObject("SELECT count(*) FROM sport_lessons", Long::class.java))
        assertEquals(
            "Synthetic section",
            jdbc.queryForObject("SELECT section_name FROM sport_lessons WHERE id = ?", String::class.java, LESSON_ID),
        )
        assertEquals(
            NOW,
            jdbc.queryForObject("SELECT last_seen_at FROM sport_lessons WHERE id = ?", { rs, _ ->
                rs.getObject(1, OffsetDateTime::class.java).toInstant()
            }, LESSON_ID),
        )
    }

    private fun assertRefreshOutcomes(context: ConfigurableApplicationContext, vararg expected: RefreshOutcome) {
        val actual = context.getBean(JdbcTemplate::class.java).query("SELECT * FROM sport_update_logs ORDER BY id") { row, _ ->
            assertEquals(NOW, row.getObject("update_timestamp", OffsetDateTime::class.java).toInstant())
            assertTrue(row.getLong("duration_millis") >= 0)
            assertEquals(0, row.getInt("updated_lessons"))
            assertEquals(0, row.getInt("skipped_lessons"))
            RefreshOutcome(
                row.getString("outcome"),
                row.getInt("received_lessons"),
                row.getInt("new_lessons_added"),
                row.getString("error_category"),
            )
        }
        assertEquals(expected.toList(), actual)
    }

    private fun assertIdleReviewsSync(context: ConfigurableApplicationContext) {
        val row = context.getBean(JdbcTemplate::class.java).queryForMap(
            "SELECT running_since, last_outcome FROM external_review_sync_state WHERE provider = 'REVIEWS_WORK_GD'",
        )
        assertEquals(mapOf<String, Any?>("running_since" to null, "last_outcome" to null), row)
    }

    private data class RefreshOutcome(val outcome: String, val received: Int, val added: Int, val category: String? = null)

    private fun assertRotatedTokens(context: ConfigurableApplicationContext) {
        val snapshot = context.getBean(ServiceCredentialStore::class.java).myItmoSnapshot()
        assertEquals("synthetic-rotated-access", snapshot.accessToken)
        assertEquals("synthetic-rotated-refresh", snapshot.refreshToken)
        assertEquals("synthetic-rotated-id", snapshot.idToken)
        assertEquals(NOW.toEpochMilli() + 3_600_000L, snapshot.accessExpiresAt)
        assertEquals(NOW.toEpochMilli() + 86_400_000L, snapshot.refreshExpiresAt)
    }

    private fun assertCredential(context: ConfigurableApplicationContext, key: String, value: String?, source: String?) {
        val row = context.getBean(JdbcTemplate::class.java).queryForMap(
            "SELECT value, status, updated_source FROM service_credentials WHERE key = ?",
            key,
        )
        assertEquals(value, row["value"])
        assertEquals(source, row["updated_source"])
        if (value == null) assertEquals("MISSING", row["status"])
    }

    private fun history(jdbc: JdbcTemplate): List<MigrationStamp> = jdbc.query(
        "SELECT version, checksum, installed_rank, installed_on FROM flyway_schema_history WHERE type = 'SQL' AND success ORDER BY installed_rank",
    ) { rs, _ -> MigrationStamp(rs.getString(1), rs.getInt(2), rs.getInt(3), rs.getTimestamp(4).toLocalDateTime()) }

    private data class MigrationStamp(val version: String, val checksum: Int, val rank: Int, val installedOn: LocalDateTime)

    private fun isolatedJdbc(schema: String): JdbcTemplate = PostgreSqlTestDatabase.container.let {
        JdbcTemplate(DriverManagerDataSource(schemaUrl(schema), it.username, it.password))
    }

    private fun schemaUrl(schema: String): String = PostgreSqlTestDatabase.container.jdbcUrl.let {
        it + (if ('?' in it) "&" else "?") + "currentSchema=$schema"
    }

    private fun newSchema() = "startup_" + UUID.randomUUID().toString().replace("-", "")

    /** Keep unrelated test @Configuration classes out of the real application's component scan. */
    private class FixtureClassFilter : TypeExcludeFilter() {
        private val root = BackendStartupTest::class.java.protectionDomain.codeSource.location.toExternalForm()
        override fun match(reader: MetadataReader, factory: MetadataReaderFactory): Boolean =
            reader.resource.url.toExternalForm().startsWith(root)
        override fun equals(other: Any?): Boolean = other is FixtureClassFilter && root == other.root
        override fun hashCode(): Int = root.hashCode()
    }

    /** A loopback JWKS endpoint with one synthetic RSA key; [token] signs an ITMO.ID-shaped access token with it. */
    private class SyntheticJwks : AutoCloseable {
        private val keys = KeyPairGenerator.getInstance("RSA").apply { initialize(2048) }.generateKeyPair()
        private val publicKey = keys.public as RSAPublicKey
        private val server = HttpServer.create(InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0).apply {
            createContext("/certs") { exchange ->
                val n = base64(publicKey.modulus)
                val e = base64(publicKey.publicExponent)
                val body = """{"keys":[{"kty":"RSA","kid":"$KEY_ID","use":"sig","alg":"RS256","n":"$n","e":"$e"}]}""".toByteArray()
                exchange.responseHeaders.add("Content-Type", "application/json")
                exchange.sendResponseHeaders(200, body.size.toLong())
                exchange.responseBody.use { it.write(body) }
            }
            start()
        }

        fun properties(): Map<String, String> = mapOf(
            "id.itmo.jwks-url" to "http://127.0.0.1:${server.address.port}/certs",
            "id.itmo.issuer" to ISSUER,
        )

        /** An access token of the app's ITMO.ID client unless [azp] or [typ] says otherwise; null leaves the claim out. */
        fun token(isu: Int, azp: String? = "student-personal-cabinet", typ: String? = "Bearer"): String =
            JWT.create().withKeyId(KEY_ID).withIssuer(ISSUER).withClaim("isu", isu)
                .apply { if (azp != null) withClaim("azp", azp) }
                .apply { if (typ != null) withClaim("typ", typ) }
                .sign(Algorithm.RSA256(publicKey, keys.private as RSAPrivateKey))

        override fun close() = server.stop(0)

        private fun base64(value: BigInteger): String =
            Base64.getUrlEncoder().withoutPadding().encodeToString(value.toByteArray().dropWhile { it == 0.toByte() }.toByteArray())

        private companion object {
            const val KEY_ID = "synthetic-startup-key"
            const val ISSUER = "https://id.example.test/realms/synthetic"
        }
    }

    private class ExternalFakes {
        val firebaseApp: FirebaseApp = mock(FirebaseApp::class.java)
        val messaging: FirebaseMessaging = mock(FirebaseMessaging::class.java)
        val verifier: ItmoJwtVerifier = mock(ItmoJwtVerifier::class.java)
        val scheduler: TaskScheduler = mock(TaskScheduler::class.java)
        val isu: IsuClient = mock(IsuClient::class.java)
        val gemini: GeminiClient = mock(GeminiClient::class.java)
        val apiRequests = AtomicInteger()
        val scheduleRequests = AtomicInteger()

        /** The refresh tokens ITMO.ID was asked to refresh. */
        val refreshTokens = CopyOnWriteArrayList<String>()

        /** Only my.itmo.ru goes down; ITMO.ID keeps answering. */
        @Volatile var available = true
        private val scheduled = mutableListOf<Runnable>()

        val myItmo = MockEngine { request ->
            if (request.url.host == "id.itmo.ru") {
                refreshTokens.add((request.body as FormDataContent).formData["refresh_token"].orEmpty())
                return@MockEngine respondJson(ROTATED_TOKENS)
            }
            apiRequests.incrementAndGet()
            if (request.url.encodedPath == "/api/sport/sign/schedule") scheduleRequests.incrementAndGet()
            assertFalse(TransactionSynchronizationManager.isActualTransactionActive(), "Upstream request inside a transaction")
            if (!available) throw IOException("Synthetic upstream unavailable")
            when (request.url.encodedPath) {
                "/api/sport/time_slots" -> envelope("""[{"id":1,"time_start":"12:00","time_end":"13:00"}]""")

                "/api/sport/sign/schedule/filters" -> envelope(
                    """{"building_id":[{"id":1,"value":"Synthetic building"}],"section_id":[{"id":1,"value":"Synthetic section"}],
                    "teacher_isu":[{"id":1,"value":"Synthetic teacher"}],"sport_type_id":[]}""",
                )

                "/api/sport/sign/schedule" -> {
                    val today = LocalDate.now(CLOCK)
                    assertEquals(today.toString(), request.url.parameters["date_start"])
                    assertEquals(today.plusDays(21).toString(), request.url.parameters["date_end"])
                    val start = OffsetDateTime.ofInstant(NOW, CLOCK.zone).withHour(12)
                    envelope(
                        """[{"date":"$today","lessons":[{"id":$LESSON_ID,"section_id":1,"section_name":"Synthetic section",
                        "section_level":1,"lesson_level":1,"type_id":1,"time_slot_id":1,"building_id":1,"teacher_isu":1,
                        "room_id":1,"room_name":"Synthetic room","date":"$start","date_end":"${start.plusHours(1)}","available":0}]}]""",
                    )
                }

                else -> error("Unexpected MyITMO request")
            }
        }

        init {
            doReturn(CLOCK).`when`(scheduler).clock
            doAnswer { invocation ->
                scheduled.add(invocation.getArgument(0))
                mock(ScheduledFuture::class.java)
            }.`when`(scheduler).schedule(
                any(Runnable::class.java) ?: Runnable { },
                any(Trigger::class.java) ?: CronTrigger("0 * * * * *"),
            )
        }

        private fun MockRequestHandleScope.envelope(result: String) = respondJson("""{"error_code":0,"result":$result}""")

        private fun MockRequestHandleScope.respondJson(body: String) =
            respond(body, headers = headersOf(HttpHeaders.ContentType, "application/json"))

        fun runScheduled(methodName: String) {
            // Spring 6.2 wraps tasks for outcome tracking; its public description delegates to the scheduled method.
            val description = "${SportUpdateService::class.java.name}.$methodName"
            val matches = scheduled.filter { it.toString() == description }
            assertEquals(1, matches.size, "Missing or duplicate scheduled task: $description; registered: $scheduled")
            matches.single().run()
        }

        fun assertNoExternalDelivery() {
            verifyNoInteractions(firebaseApp, messaging, gemini)
            // Spring legitimately invokes the mock's @PostConstruct init; no JWT verification may contact an issuer.
            verify(verifier, never()).verifyAndDecode(anyString())
            verify(verifier, never()).verifyAccessToken(anyString())
        }
    }

    companion object {
        private val NOW = Instant.parse("2026-09-08T22:30:00Z")
        private val CLOCK = Clock.fixed(NOW, ZoneId.of("Europe/Moscow"))
        private const val BOOTSTRAP = "synthetic-startup-bootstrap"
        private const val SYNC = "/api/schedule/lessons/sync"
        private const val OWNER_ISU = 920201
        private const val FRIEND_ISU = 920202
        private const val LESSON_ID = 920201L
        private const val ROTATED_TOKENS = """{"access_token":"synthetic-rotated-access","expires_in":3600,
            "refresh_token":"synthetic-rotated-refresh","refresh_expires_in":86400,"id_token":"synthetic-rotated-id"}"""
    }
}
