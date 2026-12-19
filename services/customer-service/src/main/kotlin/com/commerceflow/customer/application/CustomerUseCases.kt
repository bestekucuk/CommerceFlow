package com.commerceflow.customer.application

import com.commerceflow.customer.domain.Customer
import com.commerceflow.customer.domain.PostalAddress
import com.commerceflow.customer.domain.SavedAddress
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

/** The signed-in customer, taken from the validated token and never from the request. */
data class Caller(val customerId: UUID, val email: String?, val tokenIssuedAt: Instant)

class NotRegistered : RuntimeException("The customer is not registered yet")
class EmailMissing : RuntimeException("The account has no e-mail address")

sealed interface CustomerEvent {
    val customerId: UUID
    val email: String

    data class Registered(override val customerId: UUID, override val email: String) : CustomerEvent
    data class ContactChanged(override val customerId: UUID, override val email: String) : CustomerEvent
}

interface CustomerRepository {
    /** Returns false if the customer exists already. */
    fun insert(customer: Customer): Boolean

    fun find(id: UUID): Customer?

    /** Reads the customer and keeps others from changing it until the transaction ends. */
    fun lock(id: UUID): Customer?

    /** Stores e-mail, name and phone. */
    fun saveProfile(customer: Customer)

    fun saveAddresses(customer: Customer)
}

/** Records events for publication in the running transaction (outbox). */
interface CustomerEventPublisher {
    fun publish(event: CustomerEvent, correlationId: String)
}

/**
 * Everything a customer can do with their own record. Each operation starts from the [Caller],
 * so there is no way to address somebody else's data.
 */
open class Customers(
    private val repository: CustomerRepository,
    private val events: CustomerEventPublisher,
    private val clock: Clock = Clock.systemUTC(),
    private val ids: () -> UUID = UUID::randomUUID,
) {
    data class Registration(val customer: Customer, val created: Boolean)

    /** Called at sign-in: creates the record the first time and follows e-mail changes later. */
    @Transactional
    open fun register(caller: Caller, correlationId: String): Registration {
        val email = caller.email?.trim().orEmpty().ifEmpty { throw EmailMissing() }
        val fresh = Customer(caller.customerId, email, caller.tokenIssuedAt, null, null, emptyList(), clock.instant().truncatedTo(ChronoUnit.MILLIS))
        if (repository.insert(fresh)) {
            events.publish(CustomerEvent.Registered(fresh.id, fresh.email), correlationId)
            return Registration(fresh, created = true)
        }
        val known = locked(caller)
        val current = known.followEmail(email, caller.tokenIssuedAt)
        if (current != known) repository.saveProfile(current)
        if (current.email != known.email) events.publish(CustomerEvent.ContactChanged(current.id, current.email), correlationId)
        return Registration(current, created = false)
    }

    @Transactional(readOnly = true)
    open fun profile(caller: Caller): Customer = repository.find(caller.customerId) ?: throw NotRegistered()

    @Transactional
    open fun updateProfile(caller: Caller, fullName: String?, phone: String?): Customer =
        locked(caller).copy(fullName = fullName, phone = phone).also(repository::saveProfile)

    @Transactional
    open fun addAddress(caller: Caller, postal: PostalAddress, makeDefault: Boolean): SavedAddress {
        val id = ids()
        return changeAddresses(caller) { it.add(id, postal, makeDefault) }.address(id)
    }

    @Transactional
    open fun replaceAddress(caller: Caller, id: UUID, postal: PostalAddress, makeDefault: Boolean): SavedAddress =
        changeAddresses(caller) { it.replace(id, postal, makeDefault) }.address(id)

    @Transactional
    open fun removeAddress(caller: Caller, id: UUID) {
        changeAddresses(caller) { it.remove(id) }
    }

    private fun changeAddresses(caller: Caller, edit: (Customer) -> Customer): Customer =
        edit(locked(caller)).also(repository::saveAddresses)

    private fun locked(caller: Caller) = repository.lock(caller.customerId) ?: throw NotRegistered()
}
