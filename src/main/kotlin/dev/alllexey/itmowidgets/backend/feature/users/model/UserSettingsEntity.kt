package dev.alllexey.itmowidgets.backend.feature.users.model

import jakarta.persistence.Column
import jakarta.persistence.Entity
import jakarta.persistence.EnumType
import jakarta.persistence.Enumerated
import jakarta.persistence.FetchType
import jakarta.persistence.Id
import jakarta.persistence.JoinColumn
import jakarta.persistence.MapsId
import jakarta.persistence.OneToOne
import jakarta.persistence.Table
import org.hibernate.annotations.JdbcTypeCode
import org.hibernate.type.SqlTypes
import java.util.UUID

@Entity
@Table(name = "user_settings")
class UserSettingsEntity(
    @MapsId
    @OneToOne(fetch = FetchType.LAZY, optional = false)
    @JoinColumn(name = "user_id", nullable = false)
    var user: User,

    @Id
    @Column(name = "user_id")
    var userId: UUID = user.id,

    /**
     * Retired: the monthly auto-sign limit is global (`SportAutoSignSettings`) and Backend no longer reads this. The
     * column stays for an image-only rollback to an image that still reads it; its Kotlin and SQL (V29) defaults
     * follow the global default, so users created meanwhile get 10 there.
     */
    var autoSignLimit: Int = 10,

    @Enumerated(EnumType.STRING)
    @JdbcTypeCode(SqlTypes.VARCHAR)
    @Column(name = "sport_visibility", nullable = false, length = 16, columnDefinition = "varchar(16)")
    var sportVisibility: SharingVisibility = SharingVisibility.FRIENDS,

    @Enumerated(EnumType.STRING)
    @JdbcTypeCode(SqlTypes.VARCHAR)
    @Column(name = "schedule_visibility", nullable = false, length = 16, columnDefinition = "varchar(16)")
    var scheduleVisibility: SharingVisibility = SharingVisibility.FRIENDS,

    @Enumerated(EnumType.STRING)
    @JdbcTypeCode(SqlTypes.VARCHAR)
    @Column(name = "friends_visibility", nullable = false, length = 16, columnDefinition = "varchar(16)")
    var friendsVisibility: SharingVisibility = SharingVisibility.ALL,

    /** FRIENDS or NOBODY, never ALL; null until the owner chooses, and hidden like NOBODY until then. */
    @Enumerated(EnumType.STRING)
    @JdbcTypeCode(SqlTypes.VARCHAR)
    @Column(name = "birthday_visibility", length = 16, columnDefinition = "varchar(16)")
    var birthdayVisibility: SharingVisibility? = null,
)
