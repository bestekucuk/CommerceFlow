package com.commerceflow.payments.application

import com.commerceflow.payments.application.PaymentCommandsTest.InMemoryInbox
import com.commerceflow.payments.application.PaymentCommandsTest.InMemoryPayments
import com.commerceflow.payments.domain.Money
import com.commerceflow.payments.domain.Payment
import com.commerceflow.payments.domain.PaymentProvider
import com.commerceflow.payments.domain.PaymentStatus
import com.commerceflow.payments.domain.Refund
import com.commerceflow.payments.infrastructure.provider.FakePaymentProvider
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

class OrderCancellationsTest {
    private val now = Instant.parse("2026-12-21T10:00:00Z")
    private val clock = Clock.fixed(now, ZoneOffset.UTC)
    private val payments = InMemoryPayments()
    private val inbox = InMemoryInbox()
    private val replies = mutableListOf<PaymentReply>()
    private val publisher = object : PaymentReplyPublisher {
        override fun publish(reply: PaymentReply, cause: CommandMeta) { replies += reply }
    }
    private val order = UUID.fromString("0190d1c4-6b8c-7c3e-9f5e-00000000b001")

    /** Records every refund call; can be told to fail the first n calls. */
    private class RecordingProvider(var failures: Int = 0, var refuse: String? = null) : PaymentProvider {
        private val delegate = FakePaymentProvider()
        val refunds = mutableListOf<Triple<String, Money, String>>()
        override fun authorize(orderId: UUID, amount: Money, idempotencyKey: String) = delegate.authorize(orderId, amount, idempotencyKey)
        override fun void(reference: String) = delegate.void(reference)
        override fun refund(reference: String, amount: Money, idempotencyKey: String): Refund {
            refunds += Triple(reference, amount, idempotencyKey)
            if (failures-- > 0) throw IllegalStateException("provider unavailable")
            refuse?.let { return Refund.Refused(it) }
            return delegate.refund(reference, amount, idempotencyKey)
        }
    }

    private val provider = RecordingProvider()
    private val useCase = OrderCancellations(payments, provider, inbox, publisher, clock)

    private fun authorized(amount: Long = 129_900): Payment =
        Payment.authorized(order, Money(amount, "TRY"), "fake-auth-1", now.minusSeconds(60)).also { payments.insert(it) }

    private fun event(id: UUID = UUID.randomUUID(), orderId: UUID = order) =
        OrderCancelledEvent(CommandMeta(id, "OrderCancelled", orderId.toString(), 1, "corr"), orderId)

    @Test
    fun `an authorized payment is refunded in full, once, with the order key`() {
        val payment = authorized()
        assertThat(useCase.onOrderCancelled(event())).isEqualTo(Outcome.PROCESSED)

        val stored = payments.findByOrder(order)!!
        assertThat(stored.status).isEqualTo(PaymentStatus.REFUNDED)
        assertThat(stored.refundedAt).isEqualTo(now)
        assertThat(stored.refundReference).isEqualTo((FakePaymentProvider().refund("x", payment.amount, "refund:$order") as Refund.Done).reference)
        assertThat(provider.refunds).containsExactly(Triple("fake-auth-1", payment.amount, "refund:$order"))
        val reply = replies.single() as PaymentReply.Refunded
        assertThat(reply.amount).isEqualTo(payment.amount)
        assertThat(reply.paymentId).isEqualTo(payment.id)
        assertThat(reply.refundId).isEqualTo(stored.refundId)
    }

    @Test
    fun `the same event id is skipped by the inbox`() {
        authorized()
        val e = event()
        useCase.onOrderCancelled(e)
        assertThat(useCase.onOrderCancelled(e)).isEqualTo(Outcome.DUPLICATE)
        assertThat(provider.refunds).hasSize(1)
        assertThat(replies).hasSize(1)
    }

    @Test
    fun `a new event id for the same order changes nothing`() {
        authorized()
        useCase.onOrderCancelled(event())
        val refundId = payments.findByOrder(order)!!.refundId
        repeat(2) { assertThat(useCase.onOrderCancelled(event())).isEqualTo(Outcome.ALREADY_REFUNDED) }
        assertThat(provider.refunds).hasSize(1)
        assertThat(replies).hasSize(1)
        assertThat(payments.findByOrder(order)!!.refundId).isEqualTo(refundId)
    }

    @Test
    fun `a provider error leaves no trace and the retry uses the same key`() {
        authorized()
        provider.failures = 1
        val e = event()
        assertThatThrownBy { useCase.onOrderCancelled(e) }.isInstanceOf(IllegalStateException::class.java)
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.AUTHORIZED)
        assertThat(replies).isEmpty()

        // in production the failed transaction rolls the inbox row back; the in-memory inbox does not
        inbox.seen.clear()
        assertThat(useCase.onOrderCancelled(e)).isEqualTo(Outcome.PROCESSED)
        assertThat(provider.refunds.map { it.third }).containsExactly("refund:$order", "refund:$order")
        assertThat(replies).hasSize(1)
    }

    @Test
    fun `no payment, a voided or a declined payment contradict the cancellation`() {
        assertThatThrownBy { useCase.onOrderCancelled(event()) }.isInstanceOf(RefundNotPossible::class.java)

        payments.insert(Payment.authorized(order, Money(100, "TRY"), "fake-auth-1", now).void())
        assertThatThrownBy { useCase.onOrderCancelled(event()) }.isInstanceOf(RefundNotPossible::class.java)

        val other = UUID.randomUUID()
        payments.insert(Payment.declined(other, Money(2_000_000, "TRY"), com.commerceflow.payments.domain.DeclineReason.DECLINED, now))
        assertThatThrownBy { useCase.onOrderCancelled(event(orderId = other)) }.isInstanceOf(RefundNotPossible::class.java)

        assertThat(provider.refunds).isEmpty()
        assertThat(replies).isEmpty()
        // permanent errors are dead-lettered, never retried
        assertThat(RefundNotPossible("x")).isInstanceOf(InvalidCommand::class.java)
    }

    @Test
    fun `a permanent provider refusal is a dead-letter error and leaves the payment authorized`() {
        authorized()
        provider.refuse = "authorization expired"
        assertThatThrownBy { useCase.onOrderCancelled(event()) }
            .isInstanceOf(RefundNotPossible::class.java).hasMessageContaining("authorization expired")
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.AUTHORIZED)
        assertThat(replies).isEmpty()
    }

    @Test
    fun `invalid envelopes are rejected before any effect`() {
        authorized()
        listOf(
            event().copy(meta = event().meta.copy(eventType = "OrderConfirmed")),
            event().copy(meta = event().meta.copy(schemaVersion = 2)),
            event().copy(meta = event().meta.copy(aggregateId = UUID.randomUUID().toString())),
        ).forEach { e -> assertThatThrownBy { useCase.onOrderCancelled(e) }.isInstanceOf(InvalidCommand::class.java) }
        assertThat(inbox.seen).isEmpty()
        assertThat(provider.refunds).isEmpty()
    }

    @Test
    fun `refund is only allowed from AUTHORIZED`() {
        val p = authorized()
        val refunded = p.refund(UUID.randomUUID(), "r", now)
        assertThat(refunded.status).isEqualTo(PaymentStatus.REFUNDED)
        assertThat(refunded.amount).isEqualTo(p.amount)
        assertThatThrownBy { refunded.refund(UUID.randomUUID(), "r2", now) }.isInstanceOf(IllegalStateException::class.java)
        assertThatThrownBy { refunded.void() }.isInstanceOf(IllegalStateException::class.java)
        assertThatThrownBy { p.void().refund(UUID.randomUUID(), "r", now) }.isInstanceOf(IllegalStateException::class.java)
    }
}
