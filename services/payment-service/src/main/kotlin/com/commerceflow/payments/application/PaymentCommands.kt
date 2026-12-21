package com.commerceflow.payments.application

import com.commerceflow.payments.domain.Authorization
import com.commerceflow.payments.domain.DeclineReason
import com.commerceflow.payments.domain.Money
import com.commerceflow.payments.domain.Payment
import com.commerceflow.payments.domain.PaymentProvider
import com.commerceflow.payments.domain.PaymentRepository
import com.commerceflow.payments.domain.PaymentStatus
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.time.Instant
import java.util.UUID

/** A command that can never be processed (it goes to the dead-letter topic). */
open class InvalidCommand(message: String) : RuntimeException(message)

/** Envelope of an incoming saga command. */
data class CommandMeta(
    val eventId: UUID,
    val eventType: String,
    val aggregateId: String,
    val schemaVersion: Int,
    val correlationId: String,
)

data class AuthorizePaymentCommand(val meta: CommandMeta, val orderId: UUID, val amountMinor: Long, val currency: String)
data class VoidPaymentCommand(val meta: CommandMeta, val orderId: UUID, val paymentId: UUID?)

/** Replies to the order saga, written to the outbox in the command's transaction. */
sealed interface PaymentReply {
    val orderId: UUID

    data class Authorized(override val orderId: UUID, val paymentId: UUID, val amount: Money, val providerReference: String, val authorizedAt: Instant) : PaymentReply
    data class Failed(override val orderId: UUID, val paymentId: UUID, val reason: DeclineReason) : PaymentReply
    data class Voided(override val orderId: UUID, val paymentId: UUID?) : PaymentReply
    data class Refunded(override val orderId: UUID, val paymentId: UUID, val refundId: UUID, val amount: Money, val refundedAt: Instant) : PaymentReply
}

/** Outbox port: the reply is caused by [cause] and inherits its correlation id. */
interface PaymentReplyPublisher {
    fun publish(reply: PaymentReply, cause: CommandMeta)
}

/** Inbox port: true when the message is new for this consumer, false for a duplicate. */
interface Inbox {
    fun record(messageId: UUID, consumer: String): Boolean
}

enum class Outcome { PROCESSED, DUPLICATE, ALREADY_REFUNDED }

/**
 * Saga participant for payments (ADR-0009): authorizes and voids, always replies, and
 * repeats the earlier answer when the saga retries for the same order.
 */
open class PaymentCommands(
    private val payments: PaymentRepository,
    private val provider: PaymentProvider,
    private val inbox: Inbox,
    private val replies: PaymentReplyPublisher,
    private val clock: Clock,
) {

    // The provider call runs inside this transaction (fine for the fake provider). With a real
    // provider (CF-016) it moves out: record the intent, call, record the result.
    @Transactional(timeout = TX_TIMEOUT_SECONDS)
    open fun authorize(cmd: AuthorizePaymentCommand): Outcome {
        validate(cmd.meta, "AuthorizePayment", cmd.orderId)
        val amount = try {
            Money(cmd.amountMinor, cmd.currency)
        } catch (e: RuntimeException) {
            throw InvalidCommand("invalid amount: ${e.message}")
        }
        if (!inbox.record(cmd.meta.eventId, CONSUMER_AUTHORIZE)) return Outcome.DUPLICATE

        val existing = payments.findByOrder(cmd.orderId)
        if (existing != null) {
            if (existing.amount != amount) throw InvalidCommand("order ${cmd.orderId} was already authorized for a different amount")
            replies.publish(answerFor(existing), cmd.meta)
            return Outcome.PROCESSED
        }
        payments.findVoidMarker(cmd.orderId)?.let { voidId ->
            // the saga compensated before this authorization arrived: never take money now
            replies.publish(PaymentReply.Failed(cmd.orderId, voidId, DeclineReason.UNKNOWN), cmd.meta)
            return Outcome.PROCESSED
        }
        val now = Instant.now(clock)
        // one key per order: any re-send for the same order maps to the same provider authorization
        val payment = when (val result = provider.authorize(cmd.orderId, amount, "authorize:${cmd.orderId}")) {
            is Authorization.Approved -> Payment.authorized(cmd.orderId, amount, result.reference, now)
            is Authorization.Declined -> Payment.declined(cmd.orderId, amount, result.reason, now)
        }
        payments.insert(payment)
        replies.publish(answerFor(payment), cmd.meta)
        return Outcome.PROCESSED
    }

    @Transactional(timeout = TX_TIMEOUT_SECONDS)
    open fun void(cmd: VoidPaymentCommand): Outcome {
        validate(cmd.meta, "VoidPayment", cmd.orderId)
        if (!inbox.record(cmd.meta.eventId, CONSUMER_VOID)) return Outcome.DUPLICATE

        val payment = payments.findByOrder(cmd.orderId)
        if (payment == null) {
            // remember the void so a late AuthorizePayment cannot authorize afterwards
            if (payments.findVoidMarker(cmd.orderId) == null) payments.insertVoidMarker(cmd.orderId, UUID.randomUUID())
            replies.publish(PaymentReply.Voided(cmd.orderId, null), cmd.meta)
            return Outcome.PROCESSED
        }
        val reply = when (payment.status) {
            PaymentStatus.AUTHORIZED -> {
                provider.void(payment.providerReference!!)
                payments.updateStatus(payment.id, payment.void().status)
                PaymentReply.Voided(cmd.orderId, payment.id)
            }
            PaymentStatus.VOIDED -> PaymentReply.Voided(cmd.orderId, payment.id) // answer again
            PaymentStatus.DECLINED -> PaymentReply.Voided(cmd.orderId, null) // no authorization was ever held
            PaymentStatus.REFUNDED -> PaymentReply.Voided(cmd.orderId, payment.id) // already given back; nothing to release
        }
        replies.publish(reply, cmd.meta)
        return Outcome.PROCESSED
    }

    private fun answerFor(p: Payment): PaymentReply = when (p.status) {
        PaymentStatus.AUTHORIZED -> PaymentReply.Authorized(p.orderId, p.id, p.amount, p.providerReference!!, p.createdAt)
        PaymentStatus.DECLINED -> PaymentReply.Failed(p.orderId, p.id, p.declineReason ?: DeclineReason.UNKNOWN)
        // the saga already gave this payment back; a late retry must not revive it
        PaymentStatus.VOIDED, PaymentStatus.REFUNDED -> PaymentReply.Failed(p.orderId, p.id, DeclineReason.UNKNOWN)
    }

    private fun validate(meta: CommandMeta, type: String, orderId: UUID) {
        when {
            meta.eventType != type -> throw InvalidCommand("unexpected message type ${meta.eventType}")
            meta.schemaVersion != 1 -> throw InvalidCommand("unsupported schema version ${meta.schemaVersion}")
            meta.aggregateId != orderId.toString() -> throw InvalidCommand("aggregateId ${meta.aggregateId} does not match orderId $orderId")
        }
    }

    companion object {
        const val CONSUMER_AUTHORIZE = "payment-service.authorize-payment"
        const val CONSUMER_VOID = "payment-service.void-payment"
        const val TX_TIMEOUT_SECONDS = 10
    }
}
