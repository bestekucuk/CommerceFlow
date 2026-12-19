package com.commerceflow.customer.domain

import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.time.Instant
import java.util.UUID

class CustomerTest {
    private val t0 = Instant.parse("2026-12-19T10:00:00Z")
    private val customer = Customer(UUID.randomUUID(), "ada@example.com", t0, null, null, emptyList(), t0)
    private fun postal(line1: String = "Street 1", country: String = "TR") = PostalAddress("Ada", line1, null, "Istanbul", "34430", country)
    private val a = UUID.randomUUID()
    private val b = UUID.randomUUID()
    private val c = UUID.randomUUID()
    private fun Customer.default() = addresses.single { it.isDefault }.id

    @Test
    fun `exactly one address is the default`() {
        val two = customer.add(a, postal(), false).add(b, postal(), false)
        assertThat(two.default()).isEqualTo(a)
        val three = two.add(c, postal(), true)
        assertThat(three.default()).isEqualTo(c)
        assertThat(three.replace(c, postal("New 2"), false).default()).isEqualTo(c)
        assertThat(three.replace(b, postal(), true).default()).isEqualTo(b)
        assertThat(three.remove(a).default()).isEqualTo(c)
        assertThat(three.remove(c).default()).isEqualTo(a)
        assertThat(customer.add(a, postal(), false).remove(a).addresses).isEmpty()
    }

    @Test
    fun `replacing keeps the order and needs an existing address`() {
        val changed = customer.add(a, postal(), false).add(b, postal(), false).replace(a, postal("New 2"), false)
        assertThat(changed.addresses.map { it.id to it.postal.line1 }).containsExactly(a to "New 2", b to "Street 1")
        assertThatThrownBy { customer.replace(a, postal(), false) }.isInstanceOf(AddressNotFound::class.java)
        assertThatThrownBy { customer.remove(a) }.isInstanceOf(AddressNotFound::class.java)
    }

    @Test
    fun `the e-mail follows the newest token only`() {
        val newer = customer.followEmail("new@example.com", t0.plusSeconds(10))
        assertThat(newer.email).isEqualTo("new@example.com")
        assertThat(newer.followEmail("ada@example.com", t0.plusSeconds(10))).isEqualTo(newer)
        assertThat(newer.followEmail("ada@example.com", t0.plusSeconds(5))).isEqualTo(newer)
    }

    @Test
    fun `the e-mail is one plain address`() {
        assertThat(customer.copy(email = "o'hara+shop@mail.example.com").email).isNotEmpty()
        listOf("a,victim@x.com", "a;b@x.com", "Eve<victim@x.com>", "a@x.com\nBcc:b@x.com", "a\u0000@x.com", "a\u202E@x.com", "a@b@x.com", "\"a\"@x.com").forEach {
            assertThatThrownBy { customer.copy(email = it) }.describedAs(it).isInstanceOf(InvalidCustomer::class.java)
        }
    }

    @Test
    fun `joiners that a script needs are kept`() {
        assertThat(postal(line1 = "می\u200Cخواهم").line1).hasSize(8)
    }

    @Test
    fun `limits`() {
        val full = (1..Customer.MAX_ADDRESSES).fold(customer) { it, _ -> it.add(UUID.randomUUID(), postal(), false) }
        listOf<() -> Any>(
            { full.add(a, postal(), false) },
            { postal(line1 = " ") },
            { postal(line1 = "x".repeat(201)) },
            { postal(line1 = "a\nb") },
            { postal(country = "tr") },
            { customer.copy(phone = "call me") },
            { customer.copy(fullName = "") },
            { customer.copy(email = "nobody") },
            { postal(line1 = "left\u202Eright") },
            { postal(line1 = "\u200D ") },
        ).forEachIndexed { i, attempt -> assertThatThrownBy { attempt() }.describedAs("case $i").isInstanceOf(InvalidCustomer::class.java) }
    }
}
