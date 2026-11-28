package dev.alllexey.itmowidgets.backend.feature.admin.web

/** Every user and every friendship row in one answer, for the graph of the web admin. Users go by ISU. */
data class AdminFriendsGraph(
    val users: List<AdminGraphUser>,
    /** Accepted friendships; the direction means nothing once accepted. */
    val friendships: List<AdminGraphLink>,
    /** Pending requests, from the requester to the addressee. */
    val requests: List<AdminGraphLink>,
)

data class AdminGraphUser(val isu: Int, val name: String, val pictureUrl: String?)

data class AdminGraphLink(val from: Int, val to: Int)
