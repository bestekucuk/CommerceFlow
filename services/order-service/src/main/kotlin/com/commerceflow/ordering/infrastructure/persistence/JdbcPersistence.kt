package com.commerceflow.ordering.infrastructure.persistence

import com.commerceflow.ordering.application.Inbox
import com.commerceflow.ordering.domain.Address
import com.commerceflow.ordering.domain.Cancellation
import com.commerceflow.ordering.domain.CancellationRepository
import com.commerceflow.ordering.domain.CancellationStatus
import com.commerceflow.ordering.domain.CancelledBy
import com.commerceflow.ordering.domain.DuplicateOrderKey
import com.commerceflow.ordering.domain.InconsistentOrder
import com.commerceflow.ordering.domain.InvalidOrder
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderLine
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.OrderSummary
import com.commerceflow.ordering.domain.RejectionReason
import com.commerceflow.ordering.domain.Saga
import com.commerceflow.ordering.domain.SagaRepository
import com.commerceflow.ordering.domain.SagaState
import com.commerceflow.ordering.domain.Shipment
import com.commerceflow.ordering.domain.ShipmentStatus
import tools.jackson.databind.ObjectMapper
import tools.jackson.module.kotlin.readValue
import org.springframework.dao.CannotAcquireLockException
import org.springframework.dao.DuplicateKeyException
import org.springframework.jdbc.UncategorizedSQLException
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.ResultSet
import java.sql.Timestamp
import java.sql.Types
import java.time.Duration
import java.time.Instant
import java.util.UUID

class JdbcOrderRepository(private val jdbc: JdbcClient, private val json: ObjectMapper) : OrderRepository {

    override fun insert(order: Order, idempotencyKey: String, requestHash: String) {
        val head = jdbc.sql(
            """
            INSERT INTO orders (id, idempotency_key, request_hash, quote_id, email, shipping_address, status, rejection_reason,
                                total_minor, currency, created_at, updated_at, customer_id)
            VALUES (:id, :key, :hash, :quoteId, :email, CAST(:address AS jsonb), :status, :reason, :total, :currency, :createdAt, :updatedAt, :customerId)
            """.trimIndent(),
        )
            .param("id", order.id).param("key", idempotencyKey).param("hash", requestHash).param("quoteId", order.quoteId)
            .param("email", order.email).param("address", json.writeValueAsString(order.shippingAddress))
            .param("status", order.status.name).param("reason", order.rejectionReason?.name)
            .param("total", order.total.amountMinor).param("currency", order.total.currency)
            .param("createdAt", Timestamp.from(order.createdAt)).param("updatedAt", Timestamp.from(order.updatedAt))
            .param("customerId", order.customerId, Types.OTHER)
        try {
            head.update()
        } catch (e: DuplicateKeyException) {
            throw DuplicateOrderKey()
        }
        order.lines.forEachIndexed { i, l ->
            jdbc.sql("INSERT INTO order_line (order_id, line_no, sku, quantity, unit_price_minor) VALUES (:o, :n, :sku, :q, :p)")
                .param("o", order.id).param("n", i + 1).param("sku", l.sku).param("q", l.quantity).param("p", l.unitPrice.amountMinor)
                .update()
        }
    }

    override fun findByIdempotencyKey(key: String): Pair<Order, String>? =
        jdbc.sql("$SELECT WHERE o.idempotency_key = :key").param("key", key)
            .query { rs, _ -> rs.toRow() }
            .optional().orElse(null)
            ?.let { row -> withLines(listOf(row)).single() to row.requestHash }

    override fun find(id: UUID): Order? =
        jdbc.sql("$SELECT WHERE o.id = :id").param("id", id).query { rs, _ -> rs.toRow() }.optional().orElse(null)?.let { withLines(listOf(it)).single() }

    override fun updateStatus(id: UUID, status: OrderStatus, reason: RejectionReason?, now: Instant) {
        jdbc.sql("UPDATE orders SET status = :status, rejection_reason = :reason, updated_at = :now WHERE id = :id")
            .param("id", id).param("status", status.name).param("reason", reason?.name).param("now", Timestamp.from(now))
            .update()
    }

    override fun lock(id: UUID, waitAtMost: Duration?): Order? {
        // local to the transaction (set_config(..., true)) like SET LOCAL: nothing leaks to the next user of the connection
        if (waitAtMost != null) jdbc.sql("SELECT set_config('lock_timeout', :t, true)").param("t", "${waitAtMost.toMillis()}ms").query(String::class.java).single()
        try {
            jdbc.sql("SELECT id FROM orders WHERE id = :id FOR UPDATE").param("id", id).query(UUID::class.java).optional().orElse(null) ?: return null
        } catch (e: UncategorizedSQLException) {
            // Spring does not map PostgreSQL's lock_not_available (55P03) by itself
            if (e.sqlException?.sqlState == "55P03") throw CannotAcquireLockException("order $id is locked", e)
            throw e
        }
        return find(id)
    }

    override fun applyShipment(orderId: UUID, update: Shipment, now: Instant): Boolean =
        jdbc.sql(
            """
            UPDATE orders SET shipment_id = :sid, shipment_status = :status,
                   shipment_carrier = COALESCE(CAST(:carrier AS text), shipment_carrier),
                   shipment_tracking_number = COALESCE(CAST(:tracking AS text), shipment_tracking_number),
                   updated_at = :now
            WHERE id = :id AND status = 'CONFIRMED'
              AND (shipment_id IS NULL OR shipment_id = :sid)
              AND (shipment_status IS NULL
                   OR CASE shipment_status WHEN 'CREATED' THEN 0 WHEN 'DISPATCHED' THEN 1 ELSE 2 END < :rank)
            """.trimIndent(),
        )
            .param("id", orderId).param("sid", update.id).param("status", update.status.name).param("rank", update.status.ordinal)
            .param("carrier", update.carrier).param("tracking", update.trackingNumber).param("now", Timestamp.from(now))
            .update() == 1

    override fun page(limit: Int, after: Pair<Instant, UUID>?, customerId: UUID?): List<OrderSummary> {
        val where = listOfNotNull(
            customerId?.let { "o.customer_id = :customerId" },
            after?.let { "(o.created_at, o.id) < (:at, :id)" },
        ).joinToString(" AND ").let { if (it.isEmpty()) "" else "WHERE $it" }
        var query = jdbc.sql("$SELECT_SUMMARY $where ORDER BY o.created_at DESC, o.id DESC LIMIT :limit").param("limit", limit)
        if (customerId != null) query = query.param("customerId", customerId)
        if (after != null) query = query.param("at", Timestamp.from(after.first)).param("id", after.second)
        return query.query { rs, _ ->
            OrderSummary(
                rs.getObject("id", UUID::class.java), OrderStatus.valueOf(rs.getString("status")),
                rs.getString("rejection_reason")?.let(RejectionReason::valueOf),
                Money(rs.getLong("total_minor"), rs.getString("currency").trim()), rs.getInt("item_count"),
                rs.getTimestamp("created_at").toInstant(), rs.getTimestamp("updated_at").toInstant(),
            )
        }.list()
    }

    /** An orders row before its lines are loaded (the aggregate is only built complete). */
    private data class Row(
        val id: UUID, val quoteId: UUID, val email: String, val address: Address, val total: Money, val status: OrderStatus,
        val reason: RejectionReason?, val createdAt: Instant, val updatedAt: Instant, val requestHash: String,
        val customerId: UUID?, val shipment: Shipment?, val cancellation: Cancellation?,
    )

    /** Loads the lines of all rows in one query. */
    private fun withLines(rows: List<Row>): List<Order> {
        if (rows.isEmpty()) return emptyList()
        val currency = rows.associate { it.id to it.total.currency }
        val lines = jdbc.sql("SELECT order_id, sku, quantity, unit_price_minor FROM order_line WHERE order_id = ANY(:ids) ORDER BY order_id, line_no")
            .param("ids", rows.map { it.id }.toTypedArray())
            .query { rs, _ ->
                val id = rs.getObject("order_id", UUID::class.java)
                id to OrderLine(rs.getString("sku"), rs.getInt("quantity"), Money(rs.getLong("unit_price_minor"), currency.getValue(id)))
            }
            .list().groupBy({ it.first }, { it.second })
        return rows.map { r ->
            try {
                Order(r.id, r.quoteId, r.email, r.address, lines[r.id].orEmpty(), r.total, r.status, r.reason, r.createdAt, r.updatedAt, r.customerId, r.shipment, r.cancellation)
            } catch (e: InvalidOrder) {
                // stored data that breaks a rule is our fault, not the caller's (no 400)
                throw InconsistentOrder("stored order ${r.id}: ${e.message}")
            }
        }
    }

    private fun ResultSet.toRow() = Row(
        id = getObject("id", UUID::class.java),
        quoteId = getObject("quote_id", UUID::class.java),
        email = getString("email"),
        address = json.readValue<Address>(getString("shipping_address")),
        total = Money(getLong("total_minor"), getString("currency").trim()),
        status = OrderStatus.valueOf(getString("status")),
        reason = getString("rejection_reason")?.let(RejectionReason::valueOf),
        createdAt = getTimestamp("created_at").toInstant(),
        updatedAt = getTimestamp("updated_at").toInstant(),
        requestHash = getString("request_hash"),
        customerId = getObject("customer_id", UUID::class.java),
        shipment = getObject("shipment_id", UUID::class.java)?.let {
            Shipment(it, ShipmentStatus.valueOf(getString("shipment_status")), getString("shipment_carrier"), getString("shipment_tracking_number"))
        },
        cancellation = getString("cancellation_status")?.let {
            Cancellation(
                CancellationStatus.valueOf(it), CancelledBy.valueOf(getString("cancelled_by")), getTimestamp("requested_at").toInstant(),
                getTimestamp("decided_at")?.toInstant(), getObject("refund_id", UUID::class.java),
                getTimestamp("refunded_at")?.toInstant(), getTimestamp("stock_released_at")?.toInstant(),
            )
        },
    )

    companion object {
        // the list never reads e-mail or address, and one contradictory order cannot break a page
        private const val SELECT_SUMMARY = """SELECT o.id, o.status, o.rejection_reason, o.total_minor, o.currency, o.created_at, o.updated_at,
            (SELECT COALESCE(sum(l.quantity), 0) FROM order_line l WHERE l.order_id = o.id) AS item_count
            FROM orders o"""

        private const val SELECT = """SELECT o.id, o.quote_id, o.email, o.shipping_address::text AS shipping_address, o.status, o.rejection_reason,
            o.total_minor, o.currency, o.created_at, o.updated_at, o.request_hash, o.customer_id,
            o.shipment_id, o.shipment_status, o.shipment_carrier, o.shipment_tracking_number,
            c.status AS cancellation_status, c.cancelled_by, c.requested_at, c.decided_at, c.refund_id, c.refunded_at, c.stock_released_at
            FROM orders o LEFT JOIN order_cancellation c ON c.order_id = o.id"""
    }
}

class JdbcSagaRepository(private val jdbc: JdbcClient) : SagaRepository {

    override fun insert(saga: Saga) {
        jdbc.sql(
            """
            INSERT INTO saga (order_id, state, deadline, reservation_id, payment_id, awaiting_stock_release, awaiting_payment_void, rejection_reason,
                              reservation_expires_at, attempts, trace_parent)
            VALUES (:o, :state, :deadline, :r, :p, :s, :v, :reason, :expires, :attempts, :trace)
            """.trimIndent(),
        ).bindSaga(saga).update()
    }

    override fun lock(orderId: UUID): Saga? =
        jdbc.sql("SELECT * FROM saga WHERE order_id = :o FOR UPDATE").param("o", orderId)
            .query { rs, _ ->
                Saga(
                    orderId = rs.getObject("order_id", UUID::class.java),
                    state = SagaState.valueOf(rs.getString("state")),
                    deadline = rs.getTimestamp("deadline")?.toInstant(),
                    reservationId = rs.getObject("reservation_id", UUID::class.java),
                    paymentId = rs.getObject("payment_id", UUID::class.java),
                    awaitingStockRelease = rs.getBoolean("awaiting_stock_release"),
                    awaitingPaymentVoid = rs.getBoolean("awaiting_payment_void"),
                    rejectionReason = rs.getString("rejection_reason")?.let(RejectionReason::valueOf),
                    reservationExpiresAt = rs.getTimestamp("reservation_expires_at")?.toInstant(),
                    attempts = rs.getInt("attempts"),
                    traceParent = rs.getString("trace_parent"),
                )
            }.optional().orElse(null)

    override fun update(saga: Saga) {
        jdbc.sql(
            """
            UPDATE saga SET state = :state, deadline = :deadline, reservation_id = :r, payment_id = :p,
              awaiting_stock_release = :s, awaiting_payment_void = :v, rejection_reason = :reason,
              reservation_expires_at = :expires, attempts = :attempts, trace_parent = :trace, updated_at = now()
            WHERE order_id = :o
            """.trimIndent(),
        ).bindSaga(saga).update()
    }

    override fun due(now: Instant, limit: Int): List<UUID> =
        jdbc.sql("SELECT order_id FROM saga WHERE deadline < :now ORDER BY deadline LIMIT :limit")
            .param("now", Timestamp.from(now)).param("limit", limit)
            .query { rs, _ -> rs.getObject("order_id", UUID::class.java) }.list()

    override fun postpone(orderId: UUID, until: Instant) {
        jdbc.sql("UPDATE saga SET deadline = :until, updated_at = now() WHERE order_id = :o AND deadline IS NOT NULL")
            .param("o", orderId).param("until", Timestamp.from(until)).update()
    }

    override fun countStuck(minAttempts: Int): Int =
        jdbc.sql("SELECT count(*) FROM saga WHERE deadline IS NOT NULL AND attempts >= :n").param("n", minAttempts)
            .query(Int::class.java).single()

    private fun JdbcClient.StatementSpec.bindSaga(s: Saga) = this
        .param("o", s.orderId).param("state", s.state.name).param("deadline", s.deadline?.let(Timestamp::from))
        .param("r", s.reservationId).param("p", s.paymentId)
        .param("s", s.awaitingStockRelease).param("v", s.awaitingPaymentVoid).param("reason", s.rejectionReason?.name)
        .param("expires", s.reservationExpiresAt?.let(Timestamp::from)).param("attempts", s.attempts).param("trace", s.traceParent)
}

class JdbcCancellationRepository(private val jdbc: JdbcClient) : CancellationRepository {

    override fun insertRequested(orderId: UUID, by: CancelledBy, now: Instant) {
        jdbc.sql("INSERT INTO order_cancellation (order_id, status, cancelled_by, requested_at) VALUES (:o, 'REQUESTED', :by, :now)")
            .param("o", orderId).param("by", by.name).param("now", Timestamp.from(now)).update()
    }

    override fun decide(orderId: UUID, status: CancellationStatus, now: Instant): Boolean =
        jdbc.sql("UPDATE order_cancellation SET status = :status, decided_at = :now WHERE order_id = :o AND status = 'REQUESTED'")
            .param("o", orderId).param("status", status.name).param("now", Timestamp.from(now)).update() == 1

    override fun markRefunded(orderId: UUID, refundId: UUID, refundedAt: Instant): Boolean =
        jdbc.sql("UPDATE order_cancellation SET refund_id = :r, refunded_at = :at WHERE order_id = :o AND status = 'ACCEPTED' AND refunded_at IS NULL")
            .param("o", orderId).param("r", refundId).param("at", Timestamp.from(refundedAt)).update() == 1

    override fun markStockReleased(orderId: UUID, at: Instant): Boolean =
        jdbc.sql("UPDATE order_cancellation SET stock_released_at = :at WHERE order_id = :o AND status = 'ACCEPTED' AND stock_released_at IS NULL")
            .param("o", orderId).param("at", Timestamp.from(at)).update() == 1

    override fun countStuck(since: Instant): Int =
        jdbc.sql(
            """
            SELECT count(*) FROM order_cancellation
            WHERE status <> 'REFUSED' AND (status = 'REQUESTED' OR refunded_at IS NULL OR stock_released_at IS NULL)
              AND COALESCE(decided_at, requested_at) < :since
            """.trimIndent(),
        ).param("since", Timestamp.from(since)).query(Int::class.java).single()
}

class JdbcInbox(private val jdbc: JdbcClient) : Inbox {
    override fun record(messageId: UUID, consumer: String): Boolean =
        jdbc.sql("INSERT INTO inbox (message_id, consumer) VALUES (:id, :consumer) ON CONFLICT DO NOTHING")
            .param("id", messageId).param("consumer", consumer)
            .update() == 1
}
