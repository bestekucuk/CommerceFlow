package com.commerceflow.customer.domain

import java.time.Instant
import java.util.UUID

class InvalidCustomer(message: String) : RuntimeException(message)
class AddressNotFound(val id: UUID) : RuntimeException("Address $id not found")

/** Same limits as the shipping address of an order, so a saved address is always accepted there. */
data class PostalAddress(val name: String, val line1: String, val line2: String?, val city: String, val postalCode: String, val country: String) {
    init {
        text("name", name, 200)
        text("line1", line1, 200)
        line2?.let { text("line2", it, 200) }
        text("city", city, 100)
        text("postalCode", postalCode, 20)
        if (!COUNTRY.matches(country)) throw InvalidCustomer("country must be an ISO 3166-1 alpha-2 code")
    }

    private companion object {
        val COUNTRY = Regex("^[A-Z]{2}$")
    }
}

data class SavedAddress(val id: UUID, val postal: PostalAddress, val isDefault: Boolean)

/**
 * A customer and their address book. The e-mail belongs to the identity provider and is only
 * followed here. As long as there are addresses, exactly one of them is the default.
 */
data class Customer(
    val id: UUID,
    val email: String,
    val emailAsOf: Instant,
    val fullName: String?,
    val phone: String?,
    val addresses: List<SavedAddress>,
    val createdAt: Instant,
) {
    init {
        if (email.length > 254 || !EMAIL.matches(email) || email.any { it.isHidden() }) throw InvalidCustomer("email is invalid")
        fullName?.let { text("fullName", it, 200) }
        if (phone != null && !PHONE.matches(phone)) throw InvalidCustomer("phone must be 5..20 digits, spaces or ()+-")
        if (addresses.size > MAX_ADDRESSES) throw InvalidCustomer("at most $MAX_ADDRESSES addresses can be saved")
    }

    /** Takes over the e-mail of a newer token. Token times are whole seconds; on a tie the stored e-mail stays. */
    fun followEmail(email: String, asOf: Instant): Customer = if (asOf > emailAsOf) copy(email = email, emailAsOf = asOf) else this

    fun add(id: UUID, postal: PostalAddress, makeDefault: Boolean): Customer =
        copy(addresses = addresses + SavedAddress(id, postal, false)).withDefault(id.takeIf { makeDefault || addresses.isEmpty() })

    /** [makeDefault] = false leaves the default as it is: another address has to be chosen instead. */
    fun replace(id: UUID, postal: PostalAddress, makeDefault: Boolean): Customer {
        address(id)
        return copy(addresses = addresses.map { if (it.id == id) it.copy(postal = postal) else it }).withDefault(id.takeIf { makeDefault })
    }

    /** Removing the default makes the oldest remaining address the default. */
    fun remove(id: UUID): Customer {
        val removed = address(id)
        val rest = addresses - removed
        return copy(addresses = rest).withDefault(rest.firstOrNull()?.id.takeIf { removed.isDefault })
    }

    fun address(id: UUID): SavedAddress = addresses.find { it.id == id } ?: throw AddressNotFound(id)

    private fun withDefault(id: UUID?): Customer =
        if (id == null) this else copy(addresses = addresses.map { it.copy(isDefault = it.id == id) })

    companion object {
        const val MAX_ADDRESSES = 20
        // one plain address: nothing that a mail header could read as a second recipient or a display name
        private val EMAIL = Regex("""^[^@\s,;:<>()\[\]\\"]+@[^@\s,;:<>()\[\]\\"]+\.[^@\s,;:<>()\[\]\\"]+$""")
        private val PHONE = Regex("^[0-9 ()+-]{5,20}$")
    }
}

private fun text(field: String, value: String, max: Int) {
    if (value.length > max || value.any { it.isHidden() && it !in JOINERS } || value.all { it.isWhitespace() || it in JOINERS }) {
        throw InvalidCustomer("$field must be 1..$max visible characters")
    }
}

/** Zero-width (non-)joiner: invisible, but some scripts cannot be written without them. */
private const val JOINERS = "\u200C\u200D"

/** Control and format characters can break lines or show a text in another order than it is stored. */
private fun Char.isHidden() = category in HIDDEN
private val HIDDEN = setOf(CharCategory.CONTROL, CharCategory.FORMAT, CharCategory.LINE_SEPARATOR, CharCategory.PARAGRAPH_SEPARATOR)
