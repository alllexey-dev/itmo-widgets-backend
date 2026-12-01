package dev.alllexey.itmowidgets.backend.platform

import dev.alllexey.itmowidgets.backend.contract.ContractJson
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAccess
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAiSummariesService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAudienceStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminAuditPageService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminConnectionClientsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminDashboardService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminFeatureStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminFriendsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminModerationService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminModerationStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminReviewsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminServerStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminSheetRulesService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminSportStatsService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminSystemService
import dev.alllexey.itmowidgets.backend.feature.admin.service.AdminUsersService
import dev.alllexey.itmowidgets.backend.feature.app.service.AppVersionSettings
import dev.alllexey.itmowidgets.backend.feature.clients.service.ClientActivityService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ClientPollService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionNotificationService
import dev.alllexey.itmowidgets.backend.feature.connections.service.ConnectionService
import dev.alllexey.itmowidgets.backend.feature.connections.service.PairingService
import dev.alllexey.itmowidgets.backend.feature.links.service.SubjectLinkService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationNoticeService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationSettingsService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.RestrictionService
import dev.alllexey.itmowidgets.backend.feature.push.service.DeviceService
import dev.alllexey.itmowidgets.backend.feature.reviews.service.TeacherReviewService
import dev.alllexey.itmowidgets.backend.feature.schedule.persistence.LessonRepository
import dev.alllexey.itmowidgets.backend.feature.schedule.service.LessonContextService
import dev.alllexey.itmowidgets.backend.feature.schedule.service.LessonService
import dev.alllexey.itmowidgets.backend.feature.sheets.service.SheetRuleService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAgentBookedNotificationService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAttemptService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportAutoSignService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportFreeSignService
import dev.alllexey.itmowidgets.backend.feature.sport.service.SportSectionService
import dev.alllexey.itmowidgets.backend.feature.sport.service.UserSportLessonService
import dev.alllexey.itmowidgets.backend.feature.users.service.AccountDeletionService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserPrivacyService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserProfileService
import dev.alllexey.itmowidgets.backend.feature.users.service.UserService
import dev.alllexey.itmowidgets.backend.platform.error.ErrorCode
import dev.alllexey.itmowidgets.backend.platform.security.JwtAuthFilter
import io.swagger.v3.oas.annotations.media.Schema
import io.swagger.v3.oas.models.OpenAPI
import io.swagger.v3.oas.models.info.Info
import io.swagger.v3.oas.models.servers.Server
import io.swagger.v3.oas.models.tags.Tag
import org.junit.jupiter.api.Test
import org.springdoc.core.configuration.SpringDocConfiguration
import org.springdoc.core.configuration.SpringDocJacksonKotlinModuleConfiguration
import org.springdoc.core.configuration.SpringDocKotlinConfiguration
import org.springdoc.core.configuration.SpringDocSecurityConfiguration
import org.springdoc.core.configuration.SpringDocSpecPropertiesConfiguration
import org.springdoc.core.customizers.OpenApiCustomizer
import org.springdoc.core.customizers.OperationCustomizer
import org.springdoc.core.properties.SpringDocConfigProperties
import org.springdoc.webmvc.core.configuration.MultipleOpenApiSupportConfiguration
import org.springdoc.webmvc.core.configuration.SpringDocWebMvcConfiguration
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.beans.factory.annotation.Qualifier
import org.springframework.boot.autoconfigure.ImportAutoConfiguration
import org.springframework.boot.test.context.TestConfiguration
import org.springframework.boot.webmvc.test.autoconfigure.AutoConfigureMockMvc
import org.springframework.boot.webmvc.test.autoconfigure.WebMvcTest
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Import
import org.springframework.test.context.bean.override.mockito.MockitoBean
import org.springframework.test.web.servlet.MockMvc
import org.springframework.test.web.servlet.request.MockMvcRequestBuilders.get
import org.springframework.test.web.servlet.result.MockMvcResultMatchers.status
import org.springframework.web.servlet.mvc.method.annotation.RequestMappingHandlerMapping
import tools.jackson.databind.JsonNode
import java.nio.file.Files
import java.nio.file.Path
import java.time.Clock
import kotlin.io.path.exists
import kotlin.io.path.readBytes
import kotlin.io.path.writeText
import kotlin.test.assertEquals
import kotlin.test.assertTrue
import kotlin.test.fail

/**
 * Generates the OpenAPI document of every Backend route with springdoc (test classpath only) and compares it
 * semantically with `docs/openapi.json`. `-Popenapi.record=true` rewrites the file
 * (`./gradlew test --rerun --tests '*OpenApiSnapshotTest' -Popenapi.record=true`).
 *
 * All controllers load with mocked services: springdoc reads signatures, nothing is called. The security filter
 * chain is off, because `SecurityConfig` denies `/v3/api-docs`; production has neither springdoc nor the route.
 * Each operation is tagged with the feature package of its controller (`feature/<f>/web`) and named after the
 * controller and method.
 */
@WebMvcTest(properties = ["springdoc.writer-with-order-by-keys=true"])
@AutoConfigureMockMvc(addFilters = false)
@ImportAutoConfiguration(
    SpringDocConfiguration::class,
    SpringDocConfigProperties::class,
    SpringDocSpecPropertiesConfiguration::class,
    SpringDocSecurityConfiguration::class,
    SpringDocKotlinConfiguration::class,
    SpringDocJacksonKotlinModuleConfiguration::class,
    SpringDocWebMvcConfiguration::class,
    MultipleOpenApiSupportConfiguration::class,
)
@Import(OpenApiSnapshotTest.Customization::class)
class OpenApiSnapshotTest @Autowired constructor(
    private val mvc: MockMvc,
    @param:Qualifier("requestMappingHandlerMapping") private val mappings: RequestMappingHandlerMapping,
) {
    @MockitoBean private lateinit var jwtAuthFilter: JwtAuthFilter

    @MockitoBean private lateinit var adminAccess: AdminAccess

    @MockitoBean private lateinit var clients: ClientActivityService

    @MockitoBean private lateinit var clientPolls: ClientPollService

    @MockitoBean private lateinit var agentBooked: SportAgentBookedNotificationService

    @MockitoBean private lateinit var pairings: PairingService

    @MockitoBean private lateinit var connections: ConnectionService

    @MockitoBean private lateinit var connectionNotifications: ConnectionNotificationService

    @MockitoBean private lateinit var adminAiSummaries: AdminAiSummariesService

    @MockitoBean private lateinit var adminAudit: AdminAuditPageService

    @MockitoBean private lateinit var adminConnectionClients: AdminConnectionClientsService

    @MockitoBean private lateinit var adminDashboard: AdminDashboardService

    @MockitoBean private lateinit var adminFriends: AdminFriendsService

    @MockitoBean private lateinit var adminModeration: AdminModerationService

    @MockitoBean private lateinit var adminReviews: AdminReviewsService

    @MockitoBean private lateinit var adminSportStats: AdminSportStatsService

    @MockitoBean private lateinit var adminModerationStats: AdminModerationStatsService

    @MockitoBean private lateinit var adminFeatureStats: AdminFeatureStatsService

    @MockitoBean private lateinit var adminAudienceStats: AdminAudienceStatsService

    @MockitoBean private lateinit var adminServerStats: AdminServerStatsService

    @MockitoBean private lateinit var adminSheetRules: AdminSheetRulesService

    @MockitoBean private lateinit var adminSystem: AdminSystemService

    @MockitoBean private lateinit var adminUsers: AdminUsersService

    @MockitoBean private lateinit var appVersions: AppVersionSettings

    @MockitoBean private lateinit var links: SubjectLinkService

    @MockitoBean private lateinit var sheetRules: SheetRuleService

    @MockitoBean private lateinit var moderation: ModerationService

    @MockitoBean private lateinit var moderationSettings: ModerationSettingsService

    @MockitoBean private lateinit var moderationNotices: ModerationNoticeService

    @MockitoBean private lateinit var restrictions: RestrictionService

    @MockitoBean private lateinit var devices: DeviceService

    @MockitoBean private lateinit var reviews: TeacherReviewService

    @MockitoBean private lateinit var lessonRepository: LessonRepository

    @MockitoBean private lateinit var lessonContext: LessonContextService

    @MockitoBean private lateinit var lessons: LessonService

    @MockitoBean private lateinit var autoSign: SportAutoSignService

    @MockitoBean private lateinit var freeSign: SportFreeSignService

    @MockitoBean private lateinit var sections: SportSectionService

    @MockitoBean private lateinit var attempts: SportAttemptService

    @MockitoBean private lateinit var sportLessons: UserSportLessonService

    @MockitoBean private lateinit var privacy: UserPrivacyService

    @MockitoBean private lateinit var profiles: UserProfileService

    @MockitoBean private lateinit var users: UserService

    @MockitoBean private lateinit var accountDeletion: AccountDeletionService

    @MockitoBean private lateinit var clock: Clock

    @TestConfiguration(proxyBeanMethods = false)
    class Customization {
        /** Fixed metadata and a relative server, so the file changes only when a route or a type does. */
        @Bean
        fun document(): OpenAPI = OpenAPI()
            .info(Info().title("ITMO.Widgets Backend").version("generated").description(DESCRIPTION))
            .servers(listOf(Server().url("/").description("The Backend the client talks to")))

        /**
         * Tags each operation with its feature and names it `<controller>_<method>` (`adminUsers_revoke`), so an
         * operation keeps its id when another controller adds a method of the same name; springdoc's own ids get
         * numeric suffixes in route order.
         */
        @Bean
        fun featureOperations(): OperationCustomizer = OperationCustomizer { operation, handler ->
            operation
                .tags(listOf(feature(handler.beanType)))
                .operationId("${controllerStem(handler.beanType)}_${handler.method.name}")
        }

        /** Sealed types, nullability and `required` as the wire has them (see [OpenApiFidelity]). */
        @Bean
        fun wireFidelity(): OpenApiCustomizer = OpenApiFidelity.customizer()

        @Bean
        fun featureTags(): OpenApiCustomizer = OpenApiCustomizer { openApi ->
            openApi.tags = openApi.paths.orEmpty().values
                .flatMap { path -> path.readOperations().flatMap { it.tags.orEmpty() } }
                .toSortedSet()
                .map { Tag().name(it).description("feature/$it") }
        }
    }

    @Test
    fun `docs openapi json matches the generated document`() {
        val actual = generated()
        if (recording) {
            if (!SNAPSHOT.exists() || ContractJson.differences(ContractJson.parse(SNAPSHOT.readBytes()), actual).isNotEmpty()) {
                Files.createDirectories(SNAPSHOT.parent)
                SNAPSHOT.writeText(ContractJson.render(actual))
            }
            return
        }
        if (!SNAPSHOT.exists()) fail("Missing docs/openapi.json; generate it with $RECORD_HINT")
        val differences = ContractJson.differences(ContractJson.parse(SNAPSHOT.readBytes()), actual)
        if (differences.isNotEmpty()) {
            fail(
                "docs/openapi.json differs from the generated document:\n" +
                    differences.take(MAX_REPORTED).joinToString("\n") { "  $it" } +
                    (if (differences.size > MAX_REPORTED) "\n  … ${differences.size - MAX_REPORTED} more" else "") +
                    "\nThe file is generated, never edited or merged by hand: regenerate it with $RECORD_HINT" +
                    " and follow docs/contracts/compatibility.md for the wire change it shows.",
            )
        }
    }

    @Test
    fun `every Backend handler method is an operation of the document`() {
        val spec = generated()
        val documented = spec.path("paths").properties().flatMap { (path, item) ->
            item.properties().map { (method, _) -> "${method.uppercase()} $path" }
        }.toSortedSet()
        val handled = mappings.handlerMethods
            .filter { (_, handler) -> handler.beanType.name.startsWith(BACKEND_PACKAGE) }
            .flatMap { (info, _) ->
                info.methodsCondition.methods.flatMap { method ->
                    info.pathPatternsCondition!!.patternValues.map { "$method $it" }
                }
            }
            .toSortedSet()
        assertTrue(handled.isNotEmpty(), "no Backend handler methods found")
        assertEquals(handled, documented)
        val untagged = spec.path("paths").properties().flatMap { (path, item) ->
            item.properties().filter { (_, op) -> op.tagNames().size != 1 }.map { (method, _) -> "$method $path" }
        }
        assertEquals(emptyList(), untagged, "operations without exactly one feature tag")
        val ids = spec.path("paths").properties().flatMap { (_, item) -> item.values().map { it.path("operationId").asString() } }
        assertEquals(ids.groupingBy { it }.eachCount().filterValues { it > 1 }, emptyMap(), "duplicate operationIds")
    }

    @Test
    fun `sealed wire types are oneOf with a discriminator mapping`() {
        val schemas = generated().path("components").path("schemas")
        for (type in OpenApiFidelity.SEALED_TYPES) {
            val annotation = type.getAnnotation(Schema::class.java)
            val name = type.simpleName
            val schema = schemas.path(name)
            val property = annotation.discriminatorProperty
            val expected = annotation.discriminatorMapping.associate { it.value to SCHEMAS + it.schema.java.simpleName }
            val mapping = schema.path("discriminator").path("mapping").properties().associate { it.key to it.value.asString() }
            assertEquals(property, schema.path("discriminator").path("propertyName").asString(), "$name discriminator")
            assertEquals(expected, mapping, "$name mapping")
            assertEquals(expected.values.toSet(), schema.path("oneOf").values().map { it.path("\$ref").asString() }.toSet(), "$name oneOf")
            assertTrue(schema.path("properties").isMissingNode, "$name keeps only oneOf and the discriminator")
            for ((value, ref) in expected) {
                val subtype = schemas.path(ref.removePrefix(SCHEMAS))
                assertTrue(subtype.path("allOf").isMissingNode, "$ref still refers to its parent")
                assertTrue(subtype.path("required").any { it.asString() == property }, "$ref requires $property")
                val values = subtype.path("properties").path(property).path("enum").values().map { it.asString() }
                if (values.isNotEmpty()) assertEquals(listOf(value), values, "$ref $property")
            }
        }
    }

    @Test
    fun `every object schema has a required list`() {
        val schemas = generated().path("components").path("schemas")
        val withoutRequired = schemas.properties()
            .filter { (_, schema) -> schema.path("properties").size() > 0 && schema.path("required").isEmpty }
            .map { it.key }
        assertEquals(emptyList(), withoutRequired, "object schemas without a required list")
    }

    @Test
    fun `error codes are the ErrorCode wire strings`() {
        val schemas = generated().path("components").path("schemas")
        val errorCodes = schemas.path("ErrorDetails").path("properties").path("code").path("enum").values().map { it.asString() }
        assertEquals(ErrorCode.entries.map { it.wire }, errorCodes, "ErrorDetails.code lists every ErrorCode")
    }

    private fun generated(): JsonNode =
        ContractJson.parse(mvc.perform(get("/v3/api-docs")).andExpect(status().isOk).andReturn().response.contentAsByteArray)

    private fun JsonNode.tagNames(): List<String> = path("tags").values().map { it.asString() }

    private companion object {
        const val BACKEND_PACKAGE = "dev.alllexey.itmowidgets.backend."
        const val SCHEMAS = "#/components/schemas/"
        const val FEATURE_PREFIX = "${BACKEND_PACKAGE}feature."
        const val MAX_REPORTED = 40
        const val RECORD_HINT = "./gradlew test --rerun --tests '*OpenApiSnapshotTest' -Popenapi.record=true"
        const val DESCRIPTION =
            "Generated by OpenApiSnapshotTest from the controllers; regenerate with -Popenapi.record=true. " +
                "Every response body is the ApiResponse envelope {success, data, error{message, code}}."

        val SNAPSHOT: Path = Path.of("docs", "openapi.json").toAbsolutePath()
        val recording: Boolean = System.getProperty("openapi.record") == "true"

        fun controllerStem(controller: Class<*>): String =
            controller.simpleName.removeSuffix("Controller").replaceFirstChar { it.lowercaseChar() }

        fun feature(controller: Class<*>): String {
            val name = controller.name
            check(name.startsWith(FEATURE_PREFIX)) { "$name is not in a feature/<f>/web package" }
            return name.removePrefix(FEATURE_PREFIX).substringBefore('.')
        }
    }
}
