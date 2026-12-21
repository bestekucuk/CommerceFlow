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

enum class PaymentStatus { AUTHORIZED, DECLINED, VOIDED, REFUNDED }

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
    val refundId: UUID? = null,
    val refundReference: String? = null,
    val refundedAt: Instant? = null,
) {
    fun void(): Payment {
        check(status == PaymentStatus.AUTHORIZED) { "only an authorized payment can be voided" }
        return copy(status = PaymentStatus.VOIDED)
    }

    /** The one refund of this payment: AUTHORIZED -> REFUNDED (final), always the full amount. */
    fun refund(refundId: UUID, reference: String, now: Instant): Payment {
        check(status == PaymentStatus.AUTHORIZED) { "only an authorized payment can be refunded, status is $status" }
        return copy(status = PaymentStatus.REFUNDED, refundId = refundId, refundReference = reference, refundedAt = now)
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

    /**
     * Stores the refund of [refunded] (a payment returned by [Payment.refund]) only if the row is
     * still AUTHORIZED. False means somebody else changed it; the caller must not publish.
     */
    fun markRefunded(refunded: Payment): Boolean

    /** Id of the void that arrived before any payment for the order, or null. */
    fun findVoidMarker(orderId: UUID): UUID?

    fun insertVoidMarker(orderId: UUID, id: UUID)
}

/** Outcome of asking the provider to hold the amount. */
sealed interface Authorization {
    data class Approved(val reference: String) : Authorization
    data class Declined(val reason: DeclineReason) : Authorization
}

/** Outcome of asking the provider to refund. Transient failures are exceptions, not a result. */
sealed interface Refund {
    data class Done(val reference: String) : Refund

    /** The provider will never refund this authorization (retrying cannot help). */
    data class Refused(val reason: String) : Refund
}

/** Port to a payment provider (ADR-0013). Card data never passes through CommerceFlow. */
interface PaymentProvider {
    /** Idempotent per [idempotencyKey]. */
    fun authorize(orderId: UUID, amount: Money, idempotencyKey: String): Authorization

    /** Releases an authorization; voiding twice is fine. */
    fun void(reference: String)

    /**
     * Gives the full [amount] of the authorization [reference] back. Idempotent per
     * [idempotencyKey] (refund:<orderId>): a repeated call after a crash returns the same refund
     * and never pays twice. A permanent refusal is [Refund.Refused]; a provider that is down or
     * answers unexpectedly throws, and the event is retried.
     */
    fun refund(reference: String, amount: Money, idempotencyKey: String): Refund
}
