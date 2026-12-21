package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.CancellationRepository
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.ShipmentStatus
import org.slf4j.LoggerFactory
import org.springframework.transaction.annotation.Transactional
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.UUID

/** The order is PENDING or REJECTED: there is nothing to cancel (409 order-not-cancellable). */
class OrderNotCancellable : RuntimeException("only a confirmed order can be cancelled")

/** The parcel has left, or an earlier request was refused (409 order-already-dispatched). */
class OrderAlreadyDispatched : RuntimeException("the parcel has already left")

/**
 * Asks to cancel a confirmed order (ADR-0016). The order stays CONFIRMED: shipping-service decides
 * whether the parcel can still be stopped. At most one request per order; a repeat while it is open
 * or accepted changes nothing and writes no second event.
 */
open class CancelOrder(
    private val orders: OrderRepository,
    private val cancellations: CancellationRepository,
    private val outbox: CancellationOutbox,
    private val clock: Clock,
    private val lockTimeout: Duration = Duration.ofSeconds(2),
) {
    private val log = LoggerFactory.getLogger(javaClass)

    /** The order after the call, or null when it does not exist or [caller] may not see it (404). */
    @Transactional
    open fun handle(orderId: UUID, caller: Caller?): Order? {
        // a plain read first, so strangers and unknown ids never queue on the row lock; checked again once locked
        orders.find(orderId)?.takeIf { it.visibleTo(caller) } ?: return null
        // a person waits for this answer: a lock that stays taken is a 503, not a hanging request
        val order = orders.lock(orderId, lockTimeout)?.takeIf { it.visibleTo(caller) } ?: return null
        val existing = order.cancellation?.status
        when {
            order.status == OrderStatus.CANCELLED -> return order
            order.status != OrderStatus.CONFIRMED -> throw OrderNotCancellable()
            existing == CancellationStatus.REQUESTED || existing == CancellationStatus.ACCEPTED -> return order
            existing == CancellationStatus.REFUSED -> throw OrderAlreadyDispatched()
            order.shipment?.status.let { it == ShipmentStatus.DISPATCHED || it == ShipmentStatus.DELIVERED } -> throw OrderAlreadyDispatched()
        }
        val now = Instant.now(clock)
        // staff acting on somebody else's order, or on a guest order; owners and guests are the customer
        val by = if (caller?.orderAdmin == true && order.customerId != caller.customerId) CancelledBy.STAFF else CancelledBy.CUSTOMER
        cancellations.insertRequested(orderId, by, now)
        outbox.requested(order, Cause(orderId.toString(), null))
        log.info("cancellation requested order={} by={}", orderId, by) // no e-mail, no token; not logged for repeats
        return orders.find(orderId)
    }
}
