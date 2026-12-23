package com.commerceflow.ordering.domain

import java.time.Duration
import java.time.Instant
import java.util.UUID

/** The client's data broke an ordering rule. */
class InvalidOrder(message: String) : RuntimeException(message)

/** Prices or stored rows contradict themselves: not the client's fault, never retryable. */
class InconsistentOrder(message: String) : RuntimeException(message)

/** Another request already created an order with this Idempotency-Key. */
class DuplicateOrderKey : RuntimeException("idempotency key already used")

data class Money(val amountMinor: Long, val currency: String) {
    init {
        if (amountMinor < 0) throw InconsistentOrder("amount must not be negative")
        if (!CURRENCY.matches(currency)) throw InconsistentOrder("currency must be an ISO 4217 code")
    }

    companion object {
        private val CURRENCY = Regex("^[A-Z]{3}$")
    }
}

data class OrderLine(val sku: String, val quantity: Int, val unitPrice: Money) {
    init {
        if (quantity < 1) throw InconsistentOrder("quantity must be positive")
    }

    val lineTotal: Money
        get() = try {
            Money(Math.multiplyExact(unitPrice.amountMinor, quantity.toLong()), unitPrice.currency)
        } catch (e: ArithmeticException) {
            throw InconsistentOrder("line total is out of range")
        }
}

/** Guest shipping address (personal data: stays in order_db, never in events). */
data class Address(val name: String, val line1: String, val line2: String?, val city: String, val postalCode: String, val country: String) {
    init {
        listOf(name to 200, line1 to 200, city to 100, postalCode to 20).forEach { (v, max) ->
            if (v.isBlank() || v.length > max) throw InvalidOrder("address fields must be 1..$max characters")
        }
        if (line2 != null && line2.length > 200) throw InvalidOrder("line2 must be at most 200 characters")
        if (!Regex("^[A-Z]{2}$").matches(country)) throw InvalidOrder("country must be an ISO 3166-1 alpha-2 code")
    }
}

enum class OrderStatus { PENDING, CONFIRMED, REJECTED, CANCELLED }

enum class RejectionReason { OUT_OF_STOCK, PAYMENT_FAILED, TIMEOUT }

/** Shipment progress as reported by shipping-service; the order of the constants is the order of progress. */
enum class ShipmentStatus { CREATED, DISPATCHED, DELIVERED }

enum class CancellationStatus { REQUESTED, ACCEPTED, REFUSED }

/**
 * The kind of actor, never a person (ADR-0016). CUSTOMER includes guests: on a guest order it only says
 * "somebody who has the order id", it is no proof of identity.
 */
enum class CancelledBy { CUSTOMER, STAFF }

/**
 * A request to cancel a confirmed order (ADR-0016). REQUESTED until shipping-service decides:
 * ACCEPTED (order CANCELLED) or REFUSED (the parcel had left; order stays CONFIRMED).
 * [refundedAt] and [stockReleasedAt] are set once, after ACCEPTED.
 */
data class Cancellation(
    val status: CancellationStatus,
    val cancelledBy: CancelledBy,
    val requestedAt: Instant,
    val decidedAt: Instant? = null,
    val refundId: UUID? = null,
    val refundedAt: Instant? = null,
    val stockReleasedAt: Instant? = null,
)

data class Shipment(val id: UUID, val status: ShipmentStatus, val carrier: String?, val trackingNumber: String?)

data class Order(
    val id: UUID,
    val quoteId: UUID,
    val email: String,
    val shippingAddress: Address,
    val lines: List<OrderLine>,
    val total: Money,
    val status: OrderStatus,
    val rejectionReason: RejectionReason?,
    val createdAt: Instant,
    val updatedAt: Instant,
    /** The signed-in customer who placed it; null for a guest order. */
    val customerId: UUID? = null,
    /** Set by the first Shipment* event; the order status is not affected by it. */
    val shipment: Shipment? = null,
    val cancellation: Cancellation? = null,
) {
    init {
        if (lines.isEmpty()) throw InconsistentOrder("an order needs at least one line")
        if (!EMAIL.matches(email) || email.length > 254) throw InvalidOrder("email is invalid")
        val sum = lines.sumOf { it.lineTotal.amountMinor }
        if (lines.any { it.unitPrice.currency != total.currency } || sum != total.amountMinor) {
            throw InconsistentOrder("order total does not match its lines")
        }
    }

    companion object {
        private val EMAIL = Regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$")

        fun place(quoteId: UUID, email: String, address: Address, lines: List<OrderLine>, total: Money, now: Instant, id: UUID = UUID.randomUUID(), customerId: UUID? = null) =
            Order(id, quoteId, email.trim(), address, lines, total, OrderStatus.PENDING, null, now, now, customerId)
    }
}

/** An order in a list: read without its lines and without personal data. */
data class OrderSummary(
    val id: UUID,
    val status: OrderStatus,
    val rejectionReason: RejectionReason?,
    val total: Money,
    val itemCount: Int,
    val createdAt: Instant,
    val updatedAt: Instant,
)

interface OrderRepository {
    /** @throws DuplicateOrderKey when the key is already used */
    fun insert(order: Order, idempotencyKey: String, requestHash: String)

    /** The order created with this key and the hash of the request that created it. */
    fun findByIdempotencyKey(key: String): Pair<Order, String>?

    fun find(id: UUID): Order?

    fun updateStatus(id: UUID, status: OrderStatus, reason: RejectionReason?, now: Instant)

    /**
     * Takes the row lock of the order and returns it, or null when it does not exist. Every
     * cancellation and shipment transaction starts here, so a request and a shipment event
     * for the same order cannot miss each other. With [waitAtMost] a lock that stays taken longer
     * ends in an exception (CannotAcquireLockException) instead of waiting on, for the callers a person waits for.
     */
    fun lock(id: UUID, waitAtMost: Duration? = null): Order?

    /**
     * Records shipment progress in one conditional update. Applies only if the order is CONFIRMED,
     * has no other shipment, and the status moves forward; a missing carrier or tracking number
     * keeps the known one. Returns false when nothing changed.
     */
    fun applyShipment(orderId: UUID, update: Shipment, now: Instant): Boolean

    /** Newest first; [after] is the (createdAt, id) of the last row of the previous page. */
    fun page(limit: Int, after: Pair<Instant, UUID>?, customerId: UUID?): List<OrderSummary>
}

/** Cancellation requests, at most one per order (primary key). Always used with the order row locked. */
interface CancellationRepository {
    fun insertRequested(orderId: UUID, by: CancelledBy, now: Instant)

    /** REQUESTED becomes [status]; false when it was not REQUESTED. */
    fun decide(orderId: UUID, status: CancellationStatus, now: Instant): Boolean

    /** Sets the refund once, on an ACCEPTED cancellation; false when already set or not ACCEPTED. */
    fun markRefunded(orderId: UUID, refundId: UUID, refundedAt: Instant): Boolean

    /** Sets the stock return once, on an ACCEPTED cancellation; false when already set or not ACCEPTED. */
    fun markStockReleased(orderId: UUID, at: Instant): Boolean

    /** Open longer than [since]: REQUESTED, or ACCEPTED without refund or stock return. */
    fun countStuck(since: Instant): Int
}
