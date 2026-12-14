package com.commerceflow.ordering.application

import com.commerceflow.ordering.domain.Address
import com.commerceflow.ordering.domain.Money
import com.commerceflow.ordering.domain.Order
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.OrderStatus
import com.commerceflow.ordering.domain.RejectionReason
import com.commerceflow.ordering.domain.Saga
import com.commerceflow.ordering.domain.SagaAction
import com.commerceflow.ordering.domain.SagaRepository
import com.commerceflow.ordering.domain.SagaTimeouts
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

class PlaceOrderTest {
    private val clock = Clock.fixed(Instant.parse("2026-11-13T10:00:00Z"), ZoneOffset.UTC)
    private val quoteId = UUID.randomUUID()
    private var quote: Quote? = Quote(quoteId, listOf(Quote.Line("SHOE-42", 2, Money(129_900, "TRY"))), Money(259_800, "TRY"), false)
    private val orders = InMemoryOrders()
    private val sagas = InMemorySagas()
    private val sent = mutableListOf<String>()
    private val outbox = object : SagaOutbox {
        override fun orderCreated(order: Order, cause: Cause) { sent += "OrderCreated" }
        override fun send(action: SagaAction, order: Order, saga: Saga, cause: Cause) { sent += action.javaClass.simpleName }
    }
    private val place = PlaceOrder(QuoteClient { quote }, OrderCreation(orders, sagas, outbox, SagaTimeouts(), clock), orders, clock)
    private val address = Address("Ada Lovelace", "Istiklal Cad. 1", null, "Istanbul", "34430", "TR")
    private fun cmd(key: String = "key-00000001", email: String = "ada@example.com") = PlaceOrderCommand(key, quoteId, email, address)

    @Test
    fun `creates a pending order from the quote and starts the saga`() {
        val r = place.handle(cmd())
        assertThat(r.created).isTrue()
        assertThat(r.order.status).isEqualTo(OrderStatus.PENDING)
        assertThat(r.order.total).isEqualTo(Money(259_800, "TRY"))
        assertThat(sent).containsExactly("OrderCreated", "ReserveStock")
        assertThat(sagas.rows).containsKey(r.order.id)
    }

    @Test
    fun `the same key and body return the same order, a different body is rejected`() {
        val first = place.handle(cmd())
        val again = place.handle(cmd())
        assertThat(again.created).isFalse()
        assertThat(again.order.id).isEqualTo(first.order.id)
        assertThat(sent).hasSize(2)
        assertThatThrownBy { place.handle(cmd(email = "other@example.com")) }.isInstanceOf(IdempotencyKeyReuse::class.java)
    }

    @Test
    fun `unknown or expired quotes are rejected before anything is stored`() {
        quote = null
        assertThatThrownBy { place.handle(cmd()) }.isInstanceOf(UnknownQuote::class.java)
        quote = Quote(quoteId, listOf(Quote.Line("SHOE-42", 1, Money(100, "TRY"))), Money(100, "TRY"), expired = true)
        assertThatThrownBy { place.handle(cmd()) }.isInstanceOf(QuoteExpired::class.java)
        assertThat(orders.rows).isEmpty()
        assertThat(sent).isEmpty()
    }

    @Test
    fun `a zero total is rejected and a contradictory quote counts as a pricing failure`() {
        quote = Quote(quoteId, listOf(Quote.Line("SHOE-42", 1, Money(0, "TRY"))), Money(0, "TRY"), false)
        assertThatThrownBy { place.handle(cmd()) }.isInstanceOf(NothingToPay::class.java)
        quote = Quote(quoteId, listOf(Quote.Line("SHOE-42", 1, Money(100, "TRY"))), Money(999, "TRY"), false)
        assertThatThrownBy { place.handle(cmd()) }.isInstanceOf(PricingUnavailable::class.java)
        assertThat(orders.rows).isEmpty()
    }

    private class InMemoryOrders : OrderRepository {
        val rows = mutableMapOf<String, Pair<Order, String>>()
        override fun insert(order: Order, idempotencyKey: String, requestHash: String) { rows[idempotencyKey] = order to requestHash }
        override fun findByIdempotencyKey(key: String) = rows[key]
        override fun find(id: UUID) = rows.values.map { it.first }.find { it.id == id }
        override fun updateStatus(id: UUID, status: OrderStatus, reason: RejectionReason?, now: Instant) = Unit
        override fun page(limit: Int, after: Pair<Instant, UUID>?) = rows.values.map { it.first }
    }

    private class InMemorySagas : SagaRepository {
        val rows = mutableMapOf<UUID, Saga>()
        override fun insert(saga: Saga) { rows[saga.orderId] = saga }
        override fun lock(orderId: UUID) = rows[orderId]
        override fun update(saga: Saga) { rows[saga.orderId] = saga }
        override fun postpone(orderId: UUID, until: Instant) { rows.computeIfPresent(orderId) { _, s -> s.copy(deadline = until) } }
        override fun countStuck(minAttempts: Int) = rows.values.count { it.deadline != null && it.attempts >= minAttempts }
        override fun due(now: Instant, limit: Int) = rows.values.filter { it.deadline != null && it.deadline!! < now }.map { it.orderId }
    }
}
