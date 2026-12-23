package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Address
import com.commerceflow.ordering.domain.CancellationRepository
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.DuplicateOrderKey
import com.commerceflow.ordering.domain.InconsistentOrder
import com.commerceflow.ordering.domain.InvalidOrder
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderLine
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderSummary
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.Saga
import com.commerceflow.ordering.domain.SagaAction
import com.commerceflow.ordering.domain.SagaInput
import com.commerceflow.ordering.domain.SagaRepository
import com.commerceflow.ordering.domain.SagaState
import com.commerceflow.ordering.domain.SagaTimeouts
import com.commerceflow.ordering.domain.Shipment
import com.commerceflow.ordering.domain.ShipmentStatus
import org.springframework.transaction.annotation.Transactional
import java.security.MessageDigest
import java.time.Clock
import java.time.Instant
import java.util.UUID

class UnknownQuote(val quoteId: UUID) : RuntimeException("quote $quoteId not found")
class QuoteExpired(val quoteId: UUID) : RuntimeException("quote $quoteId expired")
class NothingToPay : RuntimeException("the quote total is zero")
class IdempotencyKeyReuse : RuntimeException("Idempotency-Key was used for a different request")

data class PlaceOrderCommand(val idempotencyKey: String, val quoteId: UUID, val email: String, val address: Address, val customerId: UUID? = null)
data class PlaceOrderResult(val order: Order, val created: Boolean)

/**
 * Places an order: reads the quote from pricing (outside any transaction), then creates the
 * order, starts the saga and writes OrderCreated + ReserveInventory in ONE transaction.
 */
class PlaceOrder(private val quotes: QuoteClient, private val creation: OrderCreation, private val orders: OrderRepository, private val clock: Clock) {

    fun handle(cmd: PlaceOrderCommand): PlaceOrderResult {
        val hash = requestHash(cmd)
        orders.findByIdempotencyKey(cmd.idempotencyKey)?.let { (order, storedHash) ->
            if (storedHash != hash) throw IdempotencyKeyReuse()
            return PlaceOrderResult(order, false)
        }
        val quote = quotes.find(cmd.quoteId) ?: throw UnknownQuote(cmd.quoteId)
        if (quote.expired) throw QuoteExpired(cmd.quoteId)
        if (quote.total.amountMinor == 0L) throw NothingToPay() // payment cannot authorize zero
        val order = try {
            Order.place(
                quoteId = quote.id, email = cmd.email, address = cmd.address,
                lines = quote.lines.map { OrderLine(it.sku, it.quantity, it.unitPrice) },
                total = quote.total, now = Instant.now(clock), customerId = cmd.customerId,
            )
        } catch (e: InconsistentOrder) {
            throw PricingUnavailable(e) // pricing's answer makes no sense: nothing is created
        }
        return try {
            PlaceOrderResult(creation.create(order, cmd.idempotencyKey, hash), true)
        } catch (e: DuplicateOrderKey) {
            // the same key raced in another request: answer with the winner
            val (winner, storedHash) = orders.findByIdempotencyKey(cmd.idempotencyKey) ?: throw e
            if (storedHash != hash) throw IdempotencyKeyReuse()
            PlaceOrderResult(winner, false)
        }
    }

    private fun requestHash(cmd: PlaceOrderCommand): String {
        // explicit field list: adding an address field must not change the hash of old requests
        val a = cmd.address
        // the owner is part of the request: somebody else's key must not return this order
        val canonical = (listOf(cmd.quoteId, cmd.email.trim().lowercase(), a.name, a.line1, a.line2.orEmpty(), a.city, a.postalCode, a.country) +
            listOfNotNull(cmd.customerId)).joinToString("\u001f")
        return MessageDigest.getInstance("SHA-256").digest(canonical.toByteArray()).joinToString("") { "%02x".format(it) }
    }
}

/** The transactional half of [PlaceOrder] (a separate bean so the proxy applies). */
open class OrderCreation(
    private val orders: OrderRepository,
    private val sagas: SagaRepository,
    private val outbox: SagaOutbox,
    private val timeouts: SagaTimeouts,
    private val clock: Clock,
    private val currentTrace: () -> String? = { null },
) {
    @Transactional
    open fun create(order: Order, idempotencyKey: String, requestHash: String): Order {
        orders.insert(order, idempotencyKey, requestHash)
        val step = Saga.start(order.id, Instant.now(clock), timeouts, currentTrace())
        sagas.insert(step.saga)
        val cause = Cause(order.id.toString(), null)
        outbox.orderCreated(order, cause)
        step.actions.forEach { outbox.send(it, order, step.saga, cause) }
        return order
    }
}

/** Who is asking, from a validated token. Guests have no Caller. */
data class Caller(val customerId: UUID, val orderAdmin: Boolean)

/** The one visibility rule of orders, for reads and for cancellation: guest orders by id, others only to their owner and order-admin. */
fun Order.visibleTo(caller: Caller?): Boolean = customerId == null || caller?.orderAdmin == true || customerId == caller?.customerId

/** One page of a list; [hasMore] says whether another order follows the last item. */
data class OrderSlice(val items: List<OrderSummary>, val hasMore: Boolean)

/** Object-level authorization of order reads, independent of the entry point. */
class GetOrders(private val orders: OrderRepository) {
    /**
     * Guest orders are readable by whoever knows their random id (the link on the confirmation
     * page). A customer's order only by that customer and order admins; for everybody else it
     * does not exist (null, i.e. 404), so ids cannot be probed.
     */
    fun one(id: UUID, caller: Caller?): Order? = orders.find(id)?.takeIf { it.visibleTo(caller) }

    /** Customers see their own orders, order admins all of them. */
    fun page(limit: Int, after: Pair<Instant, UUID>?, caller: Caller): OrderSlice {
        val rows = orders.page(limit + 1, after, customerId = if (caller.orderAdmin) null else caller.customerId)
        return OrderSlice(rows.take(limit), hasMore = rows.size > limit)
    }
}

/** A reply from a participant, already decoded and checked against its envelope. */
data class SagaReply(val messageId: UUID, val orderId: UUID, val input: SagaInput, val correlationId: String)

/** INCONSISTENT: a confirmed order's stock was released; needs a human (counted and logged at WARN). */
enum class ReplyOutcome { PROCESSED, DUPLICATE, IGNORED, INCONSISTENT }

/**
 * Drives the saga: every reply and every passed deadline is one transaction that locks the
 * saga row, applies the state machine, and writes the resulting commands/events to the
 * outbox together with the new state.
 */
open class SagaCoordinator(
    private val orders: OrderRepository,
    private val sagas: SagaRepository,
    private val outbox: SagaOutbox,
    private val inbox: Inbox,
    private val timeouts: SagaTimeouts,
    private val clock: Clock,
) {
    @Transactional
    open fun onReply(reply: SagaReply): ReplyOutcome {
        if (!inbox.record(reply.messageId, CONSUMER)) return ReplyOutcome.DUPLICATE
        val saga = sagas.lock(reply.orderId) ?: return ReplyOutcome.IGNORED // not our order
        if (saga.state == SagaState.CONFIRMED && reply.input == SagaInput.StockReleased) return ReplyOutcome.INCONSISTENT
        val changed = advance(saga, reply.input, Cause(reply.correlationId, reply.messageId.toString()))
        return if (changed) ReplyOutcome.PROCESSED else ReplyOutcome.IGNORED
    }

    /** Applies DeadlinePassed to ONE saga if it is still overdue once locked. */
    @Transactional
    open fun onDeadline(orderId: UUID): Boolean {
        val saga = sagas.lock(orderId) ?: return false
        if (saga.deadline == null || saga.deadline.isAfter(Instant.now(clock))) return false // a reply or another replica was faster
        return advance(saga, SagaInput.DeadlinePassed, Cause(orderId.toString(), null, saga.traceParent))
    }

    @Transactional
    open fun postpone(orderId: UUID, permanent: Boolean) =
        sagas.postpone(orderId, Instant.now(clock) + if (permanent) SagaTimeouts.MAX_RETRY else timeouts.compensationRetry)

    private fun advance(saga: Saga, input: SagaInput, cause: Cause): Boolean {
        val now = Instant.now(clock)
        val step = saga.on(input, now, timeouts)
        if (step.saga == saga) return false
        sagas.update(step.saga)
        val order = orders.find(saga.orderId) ?: throw InconsistentOrder("saga without order ${saga.orderId}")
        step.actions.forEach { action ->
            when (action) {
                is SagaAction.Confirm -> orders.updateStatus(order.id, OrderStatus.CONFIRMED, null, now)
                is SagaAction.Reject -> orders.updateStatus(order.id, OrderStatus.REJECTED, action.reason, now)
                else -> Unit
            }
            outbox.send(action, order, step.saga, cause)
        }
        return true
    }

    companion object {
        const val CONSUMER = "order-service.saga"
    }
}

/** A Shipment* event of shipping-service, already decoded and checked against its envelope. */
data class ShipmentReply(val messageId: UUID, val orderId: UUID, val shipment: Shipment)

/** Why an event changed nothing is told apart so the listener can log it at the right level. */
enum class ShipmentOutcome {
    PROCESSED, DUPLICATE, STALE, UNKNOWN_ORDER, NOT_CONFIRMED, OTHER_SHIPMENT,

    /** The parcel left although the order was cancelled and refunded: needs a human. Nothing is changed. */
    AFTER_CANCELLATION,
}

/**
 * Records shipment progress on the order. Inbox row, order row lock and updates are one transaction.
 * A parcel that has left (DISPATCHED, DELIVERED) refuses an open cancellation request (ADR-0016).
 */
open class ShipmentTracker(
    private val orders: OrderRepository,
    private val cancellations: CancellationRepository,
    private val inbox: Inbox,
    private val clock: Clock,
) {
    @Transactional
    open fun onShipment(reply: ShipmentReply): ShipmentOutcome {
        if (!inbox.record(reply.messageId, CONSUMER)) return ShipmentOutcome.DUPLICATE
        val order = orders.lock(reply.orderId) ?: return ShipmentOutcome.UNKNOWN_ORDER
        val left = reply.shipment.status != ShipmentStatus.CREATED
        if (left && order.cancellation?.status == CancellationStatus.ACCEPTED) return ShipmentOutcome.AFTER_CANCELLATION
        val now = Instant.now(clock)
        val applied = orders.applyShipment(reply.orderId, reply.shipment, now)
        if (order.status == OrderStatus.CONFIRMED && left) {
            cancellations.decide(reply.orderId, CancellationStatus.REFUSED, now) // only changes a REQUESTED one
        }
        return when {
            applied -> ShipmentOutcome.PROCESSED
            order.status != OrderStatus.CONFIRMED -> ShipmentOutcome.NOT_CONFIRMED
            order.shipment?.id != reply.shipment.id -> ShipmentOutcome.OTHER_SHIPMENT
            else -> ShipmentOutcome.STALE
        }
    }

    companion object {
        const val CONSUMER = "order-service.shipment"
    }
}

enum class CancellationOutcome { PROCESSED, DUPLICATE, STALE, UNKNOWN_ORDER, UNEXPECTED }

/**
 * The answers to a cancellation request (ADR-0016): shipping stopped the parcel (order CANCELLED,
 * OrderCancelled published), payment refunded, inventory returned the stock. Every answer is one
 * transaction: inbox row, order row lock, update.
 */
open class CancellationTracker(
    private val orders: OrderRepository,
    private val cancellations: CancellationRepository,
    private val outbox: CancellationOutbox,
    private val inbox: Inbox,
    private val clock: Clock,
) {
    @Transactional
    open fun onShipmentCancelled(messageId: UUID, orderId: UUID): CancellationOutcome {
        if (!inbox.record(messageId, CONSUMER)) return CancellationOutcome.DUPLICATE
        val order = orders.lock(orderId) ?: return CancellationOutcome.UNKNOWN_ORDER
        val cancellation = order.cancellation ?: return CancellationOutcome.UNEXPECTED
        return when {
            cancellation.status == CancellationStatus.ACCEPTED -> CancellationOutcome.STALE
            cancellation.status != CancellationStatus.REQUESTED || order.status != OrderStatus.CONFIRMED -> CancellationOutcome.UNEXPECTED
            else -> {
                val now = Instant.now(clock)
                cancellations.decide(orderId, CancellationStatus.ACCEPTED, now)
                orders.updateStatus(orderId, OrderStatus.CANCELLED, null, now)
                outbox.cancelled(order, cancellation.cancelledBy, Cause(orderId.toString(), messageId.toString()))
                CancellationOutcome.PROCESSED
            }
        }
    }

    @Transactional
    open fun onRefunded(messageId: UUID, orderId: UUID, refundId: UUID, refundedAt: Instant): CancellationOutcome =
        answer(messageId, orderId) { cancellations.markRefunded(orderId, refundId, refundedAt) }

    @Transactional
    open fun onStockReleased(messageId: UUID, orderId: UUID): CancellationOutcome =
        answer(messageId, orderId) { cancellations.markStockReleased(orderId, Instant.now(clock)) }

    private fun answer(messageId: UUID, orderId: UUID, mark: () -> Boolean): CancellationOutcome {
        if (!inbox.record(messageId, CONSUMER)) return CancellationOutcome.DUPLICATE
        val order = orders.lock(orderId) ?: return CancellationOutcome.UNKNOWN_ORDER
        if (order.cancellation?.status != CancellationStatus.ACCEPTED) return CancellationOutcome.UNEXPECTED
        return if (mark()) CancellationOutcome.PROCESSED else CancellationOutcome.STALE
    }

    companion object {
        const val CONSUMER = "order-service.cancellation"
    }
}

/**
 * Finds overdue sagas and advances each in its own transaction, so one saga that cannot be
 * advanced (bad row, rejected payload) never stops the timeouts of the others.
 */
class SagaDeadlines(private val coordinator: SagaCoordinator, private val sagas: SagaRepository, private val clock: Clock) {

    data class Result(val advanced: Int, val failed: Map<UUID, Exception>)

    fun run(limit: Int): Result {
        var advanced = 0
        val failed = linkedMapOf<UUID, Exception>()
        sagas.due(Instant.now(clock), limit).forEach { orderId ->
            try {
                if (coordinator.onDeadline(orderId)) advanced++
            } catch (e: Exception) {
                failed[orderId] = e
                // contradictory data will not heal soon; a registry or database hiccup will
                try {
                    coordinator.postpone(orderId, permanent = e is InconsistentOrder || e is InvalidOrder)
                } catch (p: Exception) {
                    e.addSuppressed(p) // still due: tried again in the next run, the others go on
                }
            }
        }
        return Result(advanced, failed)
    }

    fun stuck(): Int = sagas.countStuck(STUCK_AFTER_ATTEMPTS)

    companion object {
        const val STUCK_AFTER_ATTEMPTS = 3
    }
}
