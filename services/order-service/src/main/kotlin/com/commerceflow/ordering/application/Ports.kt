package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.Saga
import com.commerceflow.ordering.domain.SagaAction
import java.util.UUID

/** A price quote as pricing-service returns it (pricing-service.v1.yaml). */
data class Quote(val id: UUID, val lines: List<Line>, val total: Money, val expired: Boolean) {
    data class Line(val sku: String, val quantity: Int, val unitPrice: Money)
}

/** Synchronous read of a quote (communication-patterns.md: justified sync call). */
fun interface QuoteClient {
    /** The quote, or null when pricing does not know it. Throws [PricingUnavailable]. */
    fun find(quoteId: UUID): Quote?
}

class PricingUnavailable(cause: Throwable?) : RuntimeException("pricing-service unavailable", cause)

/**
 * Why a saga message was written: correlation id of the saga, id of the message that caused
 * it, and (timer-driven steps only) the trace to continue instead of the current one.
 */
data class Cause(val correlationId: String, val causationId: String?, val traceParent: String? = null)

/**
 * Outbox port: writes order events and saga commands in the caller's transaction.
 * Debezium relays them to cf.order.events.v1, cf.inventory.commands.v1 and cf.payment.commands.v1.
 */
interface SagaOutbox {
    fun orderCreated(order: Order, cause: Cause)
    fun send(action: SagaAction, order: Order, saga: Saga, cause: Cause)
}

/** Inbox port: true when the message is new for this consumer. */
interface Inbox {
    fun record(messageId: UUID, consumer: String): Boolean
}

/** Outbox port for the cancellation events, written in the caller's transaction (ADR-0016). */
interface CancellationOutbox {
    /** Asks shipping-service whether the parcel can still be stopped. */
    fun requested(order: Order, cause: Cause)

    /** Shipping stopped the parcel: triggers the refund and the stock return. */
    fun cancelled(order: Order, by: CancelledBy, cause: Cause)
}
