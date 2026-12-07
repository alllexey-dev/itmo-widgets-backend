package dev.alllexey.itmowidgets.backend.feature.users.web

import dev.alllexey.itmowidgets.backend.feature.users.model.SharingVisibility

/**
 * Own settings only, as Backend answers. [birthdayVisibility] is FRIENDS or NOBODY; null means the owner has not
 * chosen yet, which hides the birthday.
 */
data class UserPrivacySettings(
    val scheduleVisibility: SharingVisibility,
    val sportVisibility: SharingVisibility,
    val friendsVisibility: SharingVisibility,
    val birthdayVisibility: SharingVisibility?,
)

/**
 * The body of `PUT /api/users/me/privacy`. The first three values are required; absent values never widen access.
 * [birthdayVisibility] is optional: absent or null keeps the stored value, so an app that does not know the field
 * never changes it. ALL is refused.
 */
data class UserPrivacyUpdate(
    val scheduleVisibility: SharingVisibility,
    val sportVisibility: SharingVisibility,
    val friendsVisibility: SharingVisibility,
    val birthdayVisibility: SharingVisibility? = null,
)
