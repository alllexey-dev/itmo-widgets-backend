package dev.alllexey.itmowidgets.backend.feature.links.service

import dev.alllexey.itmowidgets.backend.feature.admin.web.AdminLinkSummary
import dev.alllexey.itmowidgets.backend.feature.links.model.LinkCategory
import dev.alllexey.itmowidgets.backend.feature.links.model.LinkRevisionStatus
import dev.alllexey.itmowidgets.backend.feature.links.model.LinkVisibility
import dev.alllexey.itmowidgets.backend.feature.links.model.ResourceUrlPolicy
import dev.alllexey.itmowidgets.backend.feature.links.model.SubjectLinkEntity
import dev.alllexey.itmowidgets.backend.feature.links.model.SubjectLinkPinEntity
import dev.alllexey.itmowidgets.backend.feature.links.model.SubjectLinkPinId
import dev.alllexey.itmowidgets.backend.feature.links.model.SubjectLinkRevisionEntity
import dev.alllexey.itmowidgets.backend.feature.links.model.SubjectLinkVoteEntity
import dev.alllexey.itmowidgets.backend.feature.links.model.SubjectLinkVoteId
import dev.alllexey.itmowidgets.backend.feature.links.persistence.SubjectLinkPinRepository
import dev.alllexey.itmowidgets.backend.feature.links.persistence.SubjectLinkRepository
import dev.alllexey.itmowidgets.backend.feature.links.persistence.SubjectLinkRevisionRepository
import dev.alllexey.itmowidgets.backend.feature.links.persistence.SubjectLinkVoteRepository
import dev.alllexey.itmowidgets.backend.feature.links.web.PinSubjectLinkRequest
import dev.alllexey.itmowidgets.backend.feature.links.web.SaveSubjectLinkRequest
import dev.alllexey.itmowidgets.backend.feature.links.web.SubjectLink
import dev.alllexey.itmowidgets.backend.feature.links.web.SubjectLinksResponse
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationAction
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationCaseReason
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationDecisionEntity
import dev.alllexey.itmowidgets.backend.feature.moderation.model.ModerationTargetType
import dev.alllexey.itmowidgets.backend.feature.moderation.model.RestrictionCapability
import dev.alllexey.itmowidgets.backend.feature.moderation.model.TargetState
import dev.alllexey.itmowidgets.backend.feature.moderation.persistence.ModerationReportRepository
import dev.alllexey.itmowidgets.backend.feature.moderation.service.CaseTargetSummary
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationReportService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationSettingsService
import dev.alllexey.itmowidgets.backend.feature.moderation.service.ModerationTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.service.NoticeSubject
import dev.alllexey.itmowidgets.backend.feature.moderation.service.RestrictionService
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationCaseTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.web.ModerationReportRequest
import dev.alllexey.itmowidgets.backend.feature.moderation.web.SubjectLinkTarget
import dev.alllexey.itmowidgets.backend.feature.moderation.web.SubmitterHistory
import dev.alllexey.itmowidgets.backend.feature.reviews.service.ReviewVerificationKick
import dev.alllexey.itmowidgets.backend.feature.schedule.service.FlowMembership
import dev.alllexey.itmowidgets.backend.feature.users.model.User
import dev.alllexey.itmowidgets.backend.feature.users.persistence.UserRepository
import dev.alllexey.itmowidgets.backend.platform.error.BusinessRuleException
import dev.alllexey.itmowidgets.backend.platform.error.InvalidRequestDataException
import dev.alllexey.itmowidgets.backend.platform.error.NotFoundException
import dev.alllexey.itmowidgets.backend.platform.error.PermissionDeniedException
import org.slf4j.LoggerFactory
import org.springframework.beans.factory.ObjectProvider
import org.springframework.data.domain.Limit
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Transactional
import org.springframework.transaction.support.TransactionSynchronization
import org.springframework.transaction.support.TransactionSynchronizationManager
import java.time.Clock
import java.time.Instant
import java.util.UUID

/** What a viewer sees of a link: the audience and the normalized URL of its approved revision. */
data class SharedLinkContent(val visibility: LinkVisibility, val normalizedUrl: String)

/**
 * Subject links of one subject and period. The link row holds the owner's current content;
 * every non-private change becomes an immutable revision, and other viewers see the latest
 * approved revision. Without premoderation the policy approves a revision at once; with it,
 * FLOW and ALL revisions wait for a moderator, and a FLOW revision is also queued for the ISU check,
 * which may approve it first (`FlowLinkIsuQueue`). Case targets are revisions.
 */
@Service
class SubjectLinkService(
    private val links: SubjectLinkRepository,
    private val revisions: SubjectLinkRevisionRepository,
    private val votes: SubjectLinkVoteRepository,
    private val pins: SubjectLinkPinRepository,
    private val users: UserRepository,
    private val views: SubjectLinkViews,
    private val flows: FlowMembership,
    private val flowOptions: FlowOptions,
    private val restrictions: RestrictionService,
    private val settings: ModerationSettingsService,
    private val moderation: ModerationService,
    private val reports: ModerationReportService,
    private val reportRows: ModerationReportRepository,
    private val isuCheck: ObjectProvider<ReviewVerificationKick>,
    private val clock: Clock,
) : ModerationTarget {

    @Transactional(readOnly = true)
    fun links(viewerId: UUID, subjectId: Long, periodKey: String): SubjectLinksResponse {
        requireScope(subjectId, periodKey)
        val viewer = user(viewerId)
        val mine = views.owned(viewer, links.findOwned(viewerId, subjectId, periodKey))
        val others = links.findVisibleCandidates(subjectId, periodKey).filter { it.owner.id != viewerId }
        val shared = views.shown(viewerId, others).collapseDuplicates()
            .sortedWith(
                compareBy<ShownLink> { it.revision.visibility == LinkVisibility.ALL }
                    .thenByDescending { it.link.score }.thenBy { it.link.createdAt }.thenBy { it.link.id },
            )
        val previous = views.shown(
            viewerId,
            links.findPrevious(subjectId, periodKey, LinkCategory.PREVIOUS_YEARS, Limit.of(PREVIOUS_LIMIT)),
        )
            .filter { it.revision.visibility == LinkVisibility.ALL && it.revision.category in LinkCategory.PREVIOUS_YEARS }
            .collapseDuplicates()
        val listed = mine.map { it.id } + shared.map { it.link.id } + previous.map { it.link.id }
        val pinned = pins.findById(SubjectLinkPinId(viewerId, subjectId, periodKey)).orElse(null)?.linkId?.takeIf { it in listed }
        return SubjectLinksResponse(
            mine,
            views.published(viewer, shared),
            views.published(viewer, previous),
            pinned,
            views.audiences(viewerId, subjectId, periodKey),
            settings.policy(TYPE).premoderation,
        )
    }

    /** The approved content of link [id] that [viewerId] sees; null when the link is missing or not shown to the viewer. */
    @Transactional(readOnly = true)
    fun sharedContent(viewerId: UUID, id: UUID): SharedLinkContent? {
        val link = links.findById(id).orElse(null) ?: return null
        val revision = views.shown(viewerId, link)?.revision ?: return null
        return SharedLinkContent(revision.visibility, revision.normalizedUrl)
    }

    /** Whether some link shows [normalizedUrl] to a flow or everybody right now, whoever the viewer is. */
    @Transactional(readOnly = true)
    fun isShared(normalizedUrl: String): Boolean = revisions.existsShared(normalizedUrl)

    /** Creates the link under the client's UUID or edits the caller's own link. */
    @Transactional
    fun save(viewerId: UUID, id: UUID, request: SaveSubjectLinkRequest): SubjectLink {
        val content = request.content()
        if (content.visibility != LinkVisibility.PRIVATE) flowOptions.requireWellFormed(request.flowOptions, content.flowId)
        val subjectName = request.subjectName.trim()
        if (subjectName.isEmpty() || subjectName.length > 200) throw InvalidRequestDataException("Invalid subject name")
        moderation.lock(TYPE)
        users.lockById(viewerId) ?: throw NotFoundException("User not found")
        links.lockById(id)
        val existing = links.findById(id).orElse(null)
        if (existing != null && existing.owner.id != viewerId) throw PermissionDeniedException("Only the owner can change this link")
        if (existing != null && (existing.subjectId != request.subjectId || existing.periodKey != request.periodKey)) {
            throw InvalidRequestDataException("The subject and period of a link cannot change")
        }
        if (content.visibility != LinkVisibility.PRIVATE) restrictions.require(viewerId, RestrictionCapability.SUBMIT_RESOURCES)
        requireAudience(viewerId, request.subjectId, request.periodKey, content)
        val changed = existing == null || existing.content() != content
        val options = if (changed && content.visibility != LinkVisibility.PRIVATE) {
            flowOptions.encode(viewerId, request.subjectId, request.periodKey, request.flowOptions)
        } else {
            null
        }
        val now = clock.instant()
        if (changed && content.visibility != LinkVisibility.PRIVATE &&
            revisions.countByOwnerSince(viewerId, now.minusSeconds(DAY_SECONDS)) >= settings.policy(TYPE).dailySubmissionLimit
        ) {
            throw BusinessRuleException("Daily submission limit reached")
        }
        val viewer = user(viewerId)
        val link = links.save(
            (
                existing ?: SubjectLinkEntity(
                    id = id, owner = viewer, subjectId = request.subjectId,
                    subjectName = subjectName, periodKey = request.periodKey, category = content.category, url = content.url,
                    normalizedUrl = content.normalizedUrl, title = content.title, visibility = content.visibility,
                    flowId = content.flowId, createdAt = now, updatedAt = now,
                )
                ).also {
                if (changed || it.subjectName != subjectName) it.updatedAt = now
                it.subjectName = subjectName
                it.replaceContent(content)
            },
        )
        if (content.visibility == LinkVisibility.PRIVATE) {
            withdrawPending(link, now)
        } else if (changed) {
            submit(link, content, options, now)
        }
        return views.owned(viewer, listOf(link)).single()
    }

    /** Deletes the caller's own link; open cases of its revisions are withdrawn and their reports removed. */
    @Transactional
    fun delete(viewerId: UUID, id: UUID) {
        moderation.lock(TYPE)
        links.lockById(id) ?: return
        val link = links.findById(id).orElseThrow { NotFoundException("Link not found") }
        if (link.owner.id != viewerId) throw PermissionDeniedException("Only the owner can delete this link")
        val history = revisions.findAllByLink(id)
        for (revision in history) {
            moderation.withdraw(TYPE, revision.id)
            reports.deleteAllFor(TYPE, revision.id)
        }
        // Votes and pins cascade in the database; managed revisions must not outlive their link.
        revisions.deleteAll(history)
        links.delete(link)
    }

    /** Pins one of the links the caller sees for the subject and period, or clears the pin. */
    @Transactional
    fun pin(viewerId: UUID, subjectId: Long, request: PinSubjectLinkRequest): SubjectLinksResponse {
        val current = links(viewerId, subjectId, request.periodKey)
        val key = SubjectLinkPinId(viewerId, subjectId, request.periodKey)
        val linkId = request.linkId
        if (linkId == null) {
            pins.deleteById(key)
            return current.copy(pinnedId = null)
        }
        if ((current.mine + current.shared + current.previous).none { it.id == linkId }) throw NotFoundException("Link not found")
        users.lockById(viewerId) ?: throw NotFoundException("User not found")
        pins.save(pins.findById(key).orElse(null)?.also { it.linkId = linkId } ?: SubjectLinkPinEntity(key, linkId))
        return current.copy(pinnedId = linkId)
    }

    /** -1 or 1 replaces the caller's vote, 0 removes it. A low score opens a VOTES case on the shown revision. */
    @Transactional
    fun vote(viewerId: UUID, id: UUID, value: Int): SubjectLink {
        if (value !in -1..1) throw InvalidRequestDataException("Vote must be -1, 0 or 1")
        restrictions.require(viewerId, RestrictionCapability.VOTE)
        moderation.lock(TYPE)
        links.lockById(id) ?: throw NotFoundException("Link not found")
        val (viewer, shown) = othersLink(viewerId, id)
        val key = SubjectLinkVoteId(id, viewerId)
        val existing = votes.findById(key).orElse(null)
        when {
            value == 0 -> existing?.let(votes::delete)
            existing != null -> existing.value = value.toShort()
            else -> votes.save(SubjectLinkVoteEntity(key, value.toShort(), clock.instant()))
        }
        votes.flush()
        val link = shown.link.also { it.score = votes.sumValues(id) }
        links.save(link)
        if (link.score <= settings.policy(TYPE).voteThreshold) moderation.openCase(TYPE, shown.revision.id, ModerationCaseReason.VOTES)
        return views.published(viewer, shown)
    }

    /** Reports the revision the caller currently sees. */
    @Transactional
    fun report(viewerId: UUID, id: UUID, request: ModerationReportRequest): SubjectLink {
        val (viewer, shown) = othersLink(viewerId, id)
        reports.report(viewerId, TYPE, shown.revision.id, request)
        return views.published(viewer, shown)
    }

    override fun targetType() = TYPE

    override fun ownerId(targetId: UUID): UUID = revision(targetId).link.owner.id

    override fun isReportable(targetId: UUID, reporterId: UUID): Boolean {
        val revision = revisions.findById(targetId).orElse(null) ?: return false
        return revision.link.owner.id != reporterId && views.shown(reporterId, revision.link)?.revision?.id == revision.id
    }

    /** A hidden link keeps its pending revision for a moderator even when premoderation is switched off. */
    override fun canAutoApprove(targetId: UUID): Boolean = revisions.findById(targetId).orElse(null)
        ?.let { it.status == LinkRevisionStatus.PENDING && it.link.hiddenAt == null } == true

    /** The revision's outcome with its link's hiding and last owner edit. */
    override fun state(targetId: UUID): TargetState? = revisions.findById(targetId).orElse(null)?.state()

    /**
     * APPROVE publishes a pending revision (an approved one stays as is). REJECT declines a pending
     * revision or withdraws an approved one, so others fall back to the previous approved content.
     * HIDE and RESTORE set and clear the link's `hidden_at` ([TargetState.after] has the rule of all four).
     */
    override fun apply(action: ModerationAction, targetId: UUID, decision: ModerationDecisionEntity) {
        val revision = revision(targetId)
        when (action) {
            ModerationAction.APPROVE, ModerationAction.REJECT, ModerationAction.HIDE, ModerationAction.RESTORE ->
                write(revision, revision.state().after(action, decision))

            ModerationAction.DISMISS -> reports.dismissAll(decision)

            ModerationAction.RESTRICT_USER -> Unit

            ModerationAction.HIDE_ALL_BY_USER -> hideAllBy(revision.link.owner.id, targetId, decision)
        }
    }

    /** Writes back the revision and link state the decision found, and the reports a DISMISS dismissed. */
    override fun revert(targetId: UUID, decision: ModerationDecisionEntity) {
        write(revision(targetId), checkNotNull(decision.prior).target)
        if (decision.action == ModerationAction.DISMISS) reports.restoreDismissedBy(decision)
    }

    /**
     * A FLOW revision may be approved for another flow of the options its author sent, and an ALL revision narrowed to
     * one of them: it becomes a FLOW revision of that flow.
     */
    override fun approvalFlow(targetId: UUID, flowId: Long): Long? {
        val revision = revision(targetId)
        if (revision.visibility == LinkVisibility.PRIVATE) {
            throw InvalidRequestDataException("Only a FLOW or ALL link can be approved for a flow")
        }
        val options = flowOptions.decode(revision.flowOptions) ?: throw InvalidRequestDataException("The link has no flow options")
        if (options.none { it.flowId == flowId }) throw InvalidRequestDataException("The flow must be one of the link's flow options")
        return flowId.takeIf { it != revision.flowId }
    }

    override fun describe(targetId: UUID, viewerId: UUID): ModerationCaseTarget {
        val revision = revision(targetId)
        val link = revision.link
        val owner = link.owner
        val viewer = user(viewerId)
        val history = SubmitterHistory(
            approved = revisions.countByOwnerAndStatus(owner.id, LinkRevisionStatus.APPROVED),
            rejected = revisions.countByOwnerAndStatus(owner.id, LinkRevisionStatus.REJECTED),
            dismissedReports = reportRows.countByReporterIdAndDismissedAtIsNotNull(owner.id),
            activeRestrictions = restrictions.activeFor(owner.id),
        )
        return SubjectLinkTarget(
            views.revision(revision),
            views.moderated(viewer, link, revision),
            views.author(viewer, owner),
            reports.activeFor(TYPE, targetId),
            history,
        )
    }

    override fun summaries(targetIds: Collection<UUID>): Map<UUID, CaseTargetSummary> {
        if (targetIds.isEmpty()) return emptyMap()
        return revisions.findAllWithLink(targetIds).associate { revision ->
            val link = revision.link
            revision.id to CaseTargetSummary(
                views.revision(revision),
                AdminLinkSummary(link.id, link.subjectId, link.subjectName, link.periodKey, link.score, link.hiddenAt != null),
                link.owner.id,
            )
        }
    }

    override fun noticeSubjects(targetIds: Collection<UUID>): Map<UUID, NoticeSubject> {
        if (targetIds.isEmpty()) return emptyMap()
        return revisions.findAllWithLink(targetIds).associate { revision ->
            val link = revision.link
            // Stored URLs are normalized `https://<host>...`, so the host is always there.
            val host = java.net.URI(revision.url).host ?: revision.url
            revision.id to NoticeSubject(
                link = NoticeSubject.Link(link.id, link.subjectId, link.subjectName, link.periodKey, revision.title, host),
            )
        }
    }

    private fun submit(link: SubjectLinkEntity, content: LinkContent, options: String?, now: Instant) {
        withdrawPending(link, now)
        // FLOW is premoderated too: flow membership comes from the schedule the author uploaded, so it proves nothing.
        // ISU may approve a FLOW revision instead of a moderator (FlowLinkIsuQueue).
        val automatic = !settings.policy(TYPE).premoderation
        val checkByIsu = !automatic && content.visibility == LinkVisibility.FLOW
        val revision = revisions.save(
            SubjectLinkRevisionEntity(
                link = link,
                number = (revisions.findLatest(link.id)?.number ?: 0) + 1, category = content.category, url = content.url,
                normalizedUrl = content.normalizedUrl, title = content.title, visibility = content.visibility,
                flowId = content.flowId, status = if (automatic) LinkRevisionStatus.APPROVED else LinkRevisionStatus.PENDING,
                submittedAt = now, decidedAt = if (automatic) now else null, isuCheckDueAt = if (checkByIsu) now else null,
                flowOptions = options,
            ),
        )
        if (automatic) {
            moderation.approveByPolicy(TYPE, revision.id)
        } else {
            moderation.openCase(TYPE, revision.id, ModerationCaseReason.SUBMISSION)
        }
        if (checkByIsu) kickIsuCheckAfterCommit()
    }

    private fun kickIsuCheckAfterCommit() {
        TransactionSynchronizationManager.registerSynchronization(object : TransactionSynchronization {
            override fun afterCommit() {
                try {
                    isuCheck.ifAvailable { it.kick() }
                } catch (error: Exception) {
                    LoggerFactory.getLogger(SubjectLinkService::class.java)
                        .warn("Flow link ISU check enqueue failed: {}", error.javaClass.simpleName)
                }
            }
        })
    }

    private fun withdrawPending(link: SubjectLinkEntity, now: Instant) {
        val pending = revisions.findPending(link.id) ?: return
        pending.status = LinkRevisionStatus.WITHDRAWN
        pending.decidedAt = now
        // Flush before a new PENDING insert: Hibernate runs inserts ahead of updates.
        revisions.saveAndFlush(pending)
        moderation.withdraw(TYPE, pending.id)
    }

    private fun SubjectLinkRevisionEntity.state() = TargetState(status.moderated, decidedAt, note, link.hiddenAt, link.updatedAt, flowId)

    /**
     * A new flow of the revision moves the link row too while the owner's current content is that revision, so the owner
     * sees the flow others see; a revert moves both back by the same rule. Only FLOW and ALL revisions change flow, and
     * the flow decides between them: a flow makes the revision FLOW, none makes it ALL again.
     */
    private fun write(revision: SubjectLinkRevisionEntity, state: TargetState) {
        val link = revision.link
        if (revision.flowId != state.flowId) {
            val visibility = if (state.flowId != null) LinkVisibility.FLOW else LinkVisibility.ALL
            val holdsRevision = link.visibility == revision.visibility && link.flowId == revision.flowId &&
                revisions.findLatest(link.id)?.id == revision.id
            if (holdsRevision) {
                link.visibility = visibility
                link.flowId = state.flowId
            }
            revision.visibility = visibility
            revision.flowId = state.flowId
        }
        revision.status = LinkRevisionStatus.of(state.revisionStatus)
        revision.decidedAt = state.decidedAt
        revision.note = state.note
        revision.link.hiddenAt = state.hiddenAt
        revisions.save(revision)
        links.save(revision.link)
    }

    private fun decide(revision: SubjectLinkRevisionEntity, status: LinkRevisionStatus, decision: ModerationDecisionEntity) {
        revision.status = status
        revision.decidedAt = decision.createdAt
        revision.note = decision.note
        revisions.save(revision)
    }

    /** Hides every published link of the author and rejects their pending revisions; private drafts stay. */
    private fun hideAllBy(ownerId: UUID, initiatingTarget: UUID, decision: ModerationDecisionEntity) {
        val visible = links.findAllByOwner(ownerId).filter { it.hiddenAt == null }
        if (visible.isNotEmpty()) {
            val published = revisions.findLatestApprovedIn(visible.map { it.id }).map { it.link.id }.toSet()
            visible.filter { it.id in published }.forEach { it.hiddenAt = decision.createdAt }
        }
        for (pending in revisions.findPendingByOwner(ownerId)) {
            decide(pending, LinkRevisionStatus.REJECTED, decision)
            // The initiating case stays open for the moderator's next decision.
            if (pending.id != initiatingTarget) moderation.withdraw(TYPE, pending.id, by = decision)
        }
    }

    /** Another owner's link the caller currently sees; own and invisible links are refused. */
    private fun othersLink(viewerId: UUID, id: UUID): Pair<User, ShownLink> {
        val link = links.findById(id).orElseThrow { NotFoundException("Link not found") }
        if (link.owner.id == viewerId) throw BusinessRuleException("Not allowed on own links")
        val shown = views.shown(viewerId, link) ?: throw NotFoundException("Link not found")
        return user(viewerId) to shown
    }

    /** A FLOW link goes to one of the author's own flows of the subject and period. */
    private fun requireAudience(userId: UUID, subjectId: Long, periodKey: String, content: LinkContent) {
        val flowId = content.flowId ?: return
        if (!flows.isMember(userId, subjectId, periodKey, flowId)) throw InvalidRequestDataException("audience_unavailable")
    }

    private fun revision(id: UUID): SubjectLinkRevisionEntity =
        revisions.findById(id).orElseThrow { NotFoundException("Link revision not found") }

    private fun user(id: UUID): User = users.findById(id).orElseThrow { NotFoundException("User not found") }

    private data class LinkContent(
        val category: LinkCategory,
        val url: String,
        val normalizedUrl: String,
        val title: String?,
        val visibility: LinkVisibility,
        val flowId: Long?,
    )

    private fun SaveSubjectLinkRequest.content(): LinkContent {
        requireScope(subjectId, periodKey)
        val trimmedTitle = title?.trim()?.takeIf { it.isNotEmpty() }
        if (trimmedTitle != null && trimmedTitle.length > 120) throw InvalidRequestDataException("Title is too long")
        if ((visibility == LinkVisibility.FLOW) != (flowId != null)) {
            throw InvalidRequestDataException("A flow is required with FLOW visibility and only with it")
        }
        val normalized = ResourceUrlPolicy.normalize(url)
        return LinkContent(category, normalized.url, normalized.normalizedUrl, trimmedTitle, visibility, flowId)
    }

    private fun SubjectLinkEntity.content() = LinkContent(category, url, normalizedUrl, title, visibility, flowId)

    private fun SubjectLinkEntity.replaceContent(content: LinkContent) {
        category = content.category
        url = content.url
        normalizedUrl = content.normalizedUrl
        title = content.title
        visibility = content.visibility
        flowId = content.flowId
    }

    /** Links with the same normalized URL show once: the highest score wins, earlier links break ties. */
    private fun List<ShownLink>.collapseDuplicates(): List<ShownLink> = groupBy { it.revision.normalizedUrl }.values
        .map { same -> same.sortedWith(compareByDescending<ShownLink> { it.link.score }.thenBy { it.link.createdAt }).first() }
        .let { kept -> filter { it in kept } }

    private fun requireScope(subjectId: Long, periodKey: String) {
        if (subjectId <= 0 || !PERIOD_KEY.matches(periodKey)) throw InvalidRequestDataException("Invalid subject or period")
    }

    private companion object {
        val TYPE = ModerationTargetType.SUBJECT_RESOURCE
        val PERIOD_KEY = Regex("^[0-9]{4}-[12]$")
        const val PREVIOUS_LIMIT = 10
        const val DAY_SECONDS = 86_400L
    }
}
