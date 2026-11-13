package com.commerceflow.payments.domain

import java.time.Instant
import java.util.UUID

/** A rule of the payments context was violated by incoming data. */
class InvalidPaymentData(message: String) : RuntimeException(message)

/** Money in minor units. Never a floating-point number. */
data class Money(val amountMinor: Long, val currency: String) {
    init {
        if (amountMinor <= 0) throw InvalidPaymentData("amount must be positive")
        if (!CURRENCY.matches(currency)) throw InvalidPaymentData("currency must be an ISO 4217 code")
    }

    companion object {
        private val CURRENCY = Regex("^[A-Z]{3}$")
    }
}

enum class PaymentStatus { AUTHORIZED, DECLINED, VOIDED }

/** Why an authorization did not succeed (mirrors the contract enum PaymentFailureReason). */
enum class DeclineReason { DECLINED, INSUFFICIENT_FUNDS, PROVIDER_ERROR, TIMEOUT, UNKNOWN }

/** The payment of one order. One per order: a retried command finds it and repeats the answer. */
data class Payment(
    val id: UUID,
    val orderId: UUID,
    val amount: Money,
    val status: PaymentStatus,
    val providerReference: String?,
    val declineReason: DeclineReason?,
    val createdAt: Instant,
) {
    fun void(): Payment {
        check(status == PaymentStatus.AUTHORIZED) { "only an authorized payment can be voided" }
        return copy(status = PaymentStatus.VOIDED)
    }

    companion object {
        fun authorized(orderId: UUID, amount: Money, reference: String, now: Instant, id: UUID = UUID.randomUUID()) =
            Payment(id, orderId, amount, PaymentStatus.AUTHORIZED, reference, null, now)

        fun declined(orderId: UUID, amount: Money, reason: DeclineReason, now: Instant, id: UUID = UUID.randomUUID()) =
            Payment(id, orderId, amount, PaymentStatus.DECLINED, null, reason, now)
    }
}

interface PaymentRepository {
    fun findByOrder(orderId: UUID): Payment?

    /** Inserts; throws if the order already has a payment (unique order_id). */
    fun insert(payment: Payment)

    fun updateStatus(id: UUID, status: PaymentStatus)

    /** Id of the void that arrived before any payment for the order, or null. */
    fun findVoidMarker(orderId: UUID): UUID?

    fun insertVoidMarker(orderId: UUID, id: UUID)
}

/** Outcome of asking the provider to hold the amount. */
sealed interface Authorization {
    data class Approved(val reference: String) : Authorization
    data class Declined(val reason: DeclineReason) : Authorization
}

/** Port to a payment provider (ADR-0013). Card data never passes through CommerceFlow. */
interface PaymentProvider {
    /** Idempotent per [idempotencyKey]. */
    fun authorize(orderId: UUID, amount: Money, idempotencyKey: String): Authorization

    /** Releases an authorization; voiding twice is fine. */
    fun void(reference: String)
}
