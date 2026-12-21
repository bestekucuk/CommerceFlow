package com.commerceflow.payments.application

import com.commerceflow.payments.domain.PaymentRepository
import com.commerceflow.payments.domain.PaymentProvider
import com.commerceflow.payments.domain.PaymentStatus
import com.commerceflow.payments.domain.Refund
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.time.Instant
import java.util.UUID

/** An OrderCancelled event that contradicts the payment (none, declined or voided): it can never succeed. */
class RefundNotPossible(message: String) : InvalidCommand(message)

data class OrderCancelledEvent(val meta: CommandMeta, val orderId: UUID)

/**
 * Refunds the payment of a cancelled order exactly once (CF-062, ADR-0016).
 *
 * One transaction holds the inbox row, the payment row lock (one payment per order), the guarded
 * AUTHORIZED -> REFUNDED change and the PaymentRefunded outbox row. Duplicates with the same event
 * id stop at the inbox; a new event id for the same order finds REFUNDED and changes nothing.
 * The provider key refund:<orderId> makes a retry after a crash (provider refunded, commit lost)
 * return the same refund instead of paying twice.
 */
open class OrderCancellations(
    private val payments: PaymentRepository,
    private val provider: PaymentProvider,
    private val inbox: Inbox,
    private val replies: PaymentReplyPublisher,
    private val clock: Clock,
    private val ids: () -> UUID = UUID::randomUUID,
) {

    // As in PaymentCommands.authorize, the provider call runs inside the transaction (fake provider).
    // With a real provider (CF-016) it moves out: record the intent, call, record the result.
    @Transactional(timeout = PaymentCommands.TX_TIMEOUT_SECONDS)
    open fun onOrderCancelled(event: OrderCancelledEvent): Outcome {
        validate(event)
        if (!inbox.record(event.meta.eventId, CONSUMER)) return Outcome.DUPLICATE

        val payment = payments.findByOrder(event.orderId) // FOR UPDATE: parallel deliveries queue here
            ?: throw RefundNotPossible("order ${event.orderId} was cancelled but has no payment")
        when (payment.status) {
            PaymentStatus.AUTHORIZED -> Unit
            // the outbox row written with this status is the answer; a second event would be a lie
            PaymentStatus.REFUNDED -> return Outcome.ALREADY_REFUNDED
            PaymentStatus.VOIDED, PaymentStatus.DECLINED ->
                throw RefundNotPossible("order ${event.orderId} was cancelled but its payment is ${payment.status}, nothing to refund")
        }
        val reference = when (val result = provider.refund(payment.providerReference!!, payment.amount, "refund:${event.orderId}")) {
            is Refund.Done -> result.reference
            is Refund.Refused -> throw RefundNotPossible("provider refused to refund order ${event.orderId}: ${result.reason}")
        }
        val refunded = payment.refund(ids(), reference, Instant.now(clock))
        check(payments.markRefunded(refunded)) { "payment ${payment.id} left AUTHORIZED while it was locked" }
        replies.publish(
            PaymentReply.Refunded(refunded.orderId, refunded.id, refunded.refundId!!, refunded.amount, refunded.refundedAt!!),
            event.meta,
        )
        return Outcome.PROCESSED
    }

    private fun validate(event: OrderCancelledEvent) {
        val meta = event.meta
        when {
            meta.eventType != "OrderCancelled" -> throw InvalidCommand("unexpected message type ${meta.eventType}")
            meta.schemaVersion != 1 -> throw InvalidCommand("unsupported schema version ${meta.schemaVersion}")
            meta.aggregateId != event.orderId.toString() -> throw InvalidCommand("aggregateId ${meta.aggregateId} does not match orderId ${event.orderId}")
        }
    }

    companion object {
        const val CONSUMER = "payment-service.order-cancelled"
    }
}
