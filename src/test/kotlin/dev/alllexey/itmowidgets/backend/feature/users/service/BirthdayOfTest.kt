package dev.alllexey.itmowidgets.backend.feature.users.service

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class BirthdayOfTest {
    @Test
    fun `keeps the month and day of an ISO birthdate and drops the year`() {
        assertEquals("03-12", birthdayOf("2005-03-12"))
        assertEquals("12-07", birthdayOf(" 1999-12-07 "))
        // Born on 29 February: the day is real whatever the stored year would say.
        assertEquals("02-29", birthdayOf("2004-02-29"))
        assertEquals("02-29", birthdayOf("2005-02-29"))
    }

    @Test
    fun `anything that is not a calendar day is no birthday`() {
        val values = listOf(null, "", "2005", "2005-03", "12.03.2005", "2005-13-01", "2005-00-10", "2005-02-30", "2005-04-31")
        for (value in values + "2005-03-12T00:00:00Z") {
            assertNull(birthdayOf(value), "birthdate $value")
        }
    }
}
