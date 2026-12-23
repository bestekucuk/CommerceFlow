package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.InconsistentOrder
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.OrderSummary
import com.commerceflow.ordering.domain.RejectionReason
import com.commerceflow.ordering.domain.Saga
import com.commerceflow.ordering.domain.SagaAction
import com.commerceflow.ordering.domain.SagaRepository
import com.commerceflow.ordering.domain.SagaTimeouts
import com.commerceflow.ordering.domain.Shipment
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

/** One saga that cannot be advanced is put back; how long depends on whether time can heal it. */
class SagaDeadlinesTest {
    private val now = Instant.parse("2026-12-18T10:00:00Z")
    private val clock = Clock.fixed(now, ZoneOffset.UTC)
    private val timeouts = SagaTimeouts(Duration.ofSeconds(30), Duration.ofSeconds(20))
    private val broken = UUID.randomUUID()
    private val flaky = UUID.randomUUID()
    private val unwritable = UUID.randomUUID()
    private val postponed = mutableMapOf<UUID, Instant>()

    private val sagas = object : SagaRepository {
        override fun insert(saga: Saga) = Unit
        override fun lock(orderId: UUID) = Saga.start(orderId, now.minusSeconds(60), timeouts).saga
        override fun update(saga: Saga) = Unit
        override fun due(now: Instant, limit: Int) = listOf(unwritable, broken, flaky)
        override fun postpone(orderId: UUID, until: Instant) {
            check(orderId != unwritable) { "database gone" }
            postponed[orderId] = until
        }
        override fun countStuck(minAttempts: Int) = 0
    }
    private val orders = object : OrderRepository {
        override fun insert(order: Order, idempotencyKey: String, requestHash: String) = Unit
        override fun findByIdempotencyKey(key: String): Pair<Order, String>? = null
        override fun find(id: UUID): Order? = if (id == broken) throw InconsistentOrder("contradictory row") else error("connection lost")
        override fun updateStatus(id: UUID, status: OrderStatus, reason: RejectionReason?, now: Instant) = Unit
        override fun lock(id: UUID, waitAtMost: java.time.Duration?): Order? = find(id)
        override fun applyShipment(orderId: UUID, update: Shipment, now: Instant) = false
        override fun page(limit: Int, after: Pair<Instant, UUID>?, customerId: UUID?) = emptyList<OrderSummary>()
    }
    private val outbox = object : SagaOutbox {
        override fun orderCreated(order: Order, cause: Cause) = Unit
        override fun send(action: SagaAction, order: Order, saga: Saga, cause: Cause) = Unit
    }
    private val inbox = object : Inbox {
        override fun record(messageId: UUID, consumer: String) = true
    }

    @Test
    fun `transient failures come back soon, broken sagas later, and a failing postpone does not stop the batch`() {
        val result = SagaDeadlines(SagaCoordinator(orders, sagas, outbox, inbox, timeouts, clock), sagas, clock).run(50)
        assertThat(result.advanced).isZero()
        assertThat(result.failed.keys).containsExactly(unwritable, broken, flaky)
        assertThat(postponed).containsOnly(
            org.assertj.core.api.Assertions.entry(broken, now + SagaTimeouts.MAX_RETRY),
            org.assertj.core.api.Assertions.entry(flaky, now + timeouts.compensationRetry),
        )
        assertThat(result.failed.getValue(unwritable).suppressed).hasSize(1)
    }
}
