package com.commerceflow.payments.application

import com.commerceflow.payments.domain.DeclineReason
import com.commerceflow.payments.domain.Payment
import com.commerceflow.payments.domain.PaymentRepository
import com.commerceflow.payments.domain.PaymentStatus
import com.commerceflow.payments.infrastructure.provider.FakePaymentProvider
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID

class PaymentCommandsTest {
    private val clock = Clock.fixed(Instant.parse("2026-11-13T10:00:00Z"), ZoneOffset.UTC)
    private val payments = InMemoryPayments()
    private val inbox = InMemoryInbox()
    private val replies = mutableListOf<Pair<PaymentReply, CommandMeta>>()
    private val publisher = object : PaymentReplyPublisher {
        override fun publish(reply: PaymentReply, cause: CommandMeta) { replies += reply to cause }
    }
    private val commands = PaymentCommands(payments, FakePaymentProvider(), inbox, publisher, clock)
    private val order = UUID.fromString("0190d1c4-6b8c-7c3e-9f5e-00000000a001")

    private fun meta(type: String, orderId: UUID = order, id: UUID = UUID.randomUUID()) = CommandMeta(id, type, orderId.toString(), 1, orderId.toString())
    private fun authorize(amount: Long, m: CommandMeta = meta("AuthorizePayment")) = AuthorizePaymentCommand(m, order, amount, "TRY")
    private fun void(m: CommandMeta = meta("VoidPayment")) = VoidPaymentCommand(m, order, null)

    @Test
    fun `amounts up to the fake limit are authorized`() {
        val m = meta("AuthorizePayment")
        assertThat(commands.authorize(authorize(1_000_000, m))).isEqualTo(Outcome.PROCESSED)
        val (reply, cause) = replies.single()
        assertThat(reply).isInstanceOf(PaymentReply.Authorized::class.java)
        assertThat((reply as PaymentReply.Authorized).amount.amountMinor).isEqualTo(1_000_000)
        assertThat(cause).isEqualTo(m)
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.AUTHORIZED)
    }

    @Test
    fun `amounts above the limit are declined, which is a business outcome`() {
        commands.authorize(authorize(1_000_001))
        val reply = replies.single().first as PaymentReply.Failed
        assertThat(reply.reason).isEqualTo(DeclineReason.DECLINED)
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.DECLINED)
    }

    @Test
    fun `a duplicate command has no second effect and a retry repeats the answer`() {
        val m = meta("AuthorizePayment")
        commands.authorize(authorize(500, m))
        assertThat(commands.authorize(authorize(500, m))).isEqualTo(Outcome.DUPLICATE)
        assertThat(replies).hasSize(1)

        commands.authorize(authorize(500)) // saga retry with a new command id
        assertThat(replies).hasSize(2)
        assertThat((replies[1].first as PaymentReply.Authorized).paymentId).isEqualTo((replies[0].first as PaymentReply.Authorized).paymentId)
        assertThat(payments.rows).hasSize(1)
    }

    @Test
    fun `a void before any authorization blocks a later authorization`() {
        commands.void(void())
        assertThat((replies[0].first as PaymentReply.Voided).paymentId).isNull()
        commands.authorize(authorize(500))
        assertThat(replies[1].first).isInstanceOf(PaymentReply.Failed::class.java)
        assertThat(payments.rows).isEmpty()
        commands.void(void()) // a second void keeps one marker and answers again
        assertThat(payments.markers).hasSize(1)
    }

    @Test
    fun `voiding a declined payment reports that nothing was held`() {
        commands.authorize(authorize(2_000_000))
        commands.void(void())
        assertThat((replies[1].first as PaymentReply.Voided).paymentId).isNull()
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.DECLINED)
    }

    @Test
    fun `a retry with a different amount is rejected`() {
        commands.authorize(authorize(500))
        assertThatThrownBy { commands.authorize(authorize(600)) }.isInstanceOf(InvalidCommand::class.java)
        assertThat(replies).hasSize(1)
    }

    @Test
    fun `void releases an authorization, always replies and blocks a late retry`() {
        commands.authorize(authorize(500))
        commands.void(void())
        val voided = replies[1].first as PaymentReply.Voided
        assertThat(voided.paymentId).isNotNull()
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.VOIDED)

        commands.authorize(authorize(500)) // late retry after compensation
        assertThat(replies[2].first).isInstanceOf(PaymentReply.Failed::class.java)
        assertThat(payments.findByOrder(order)!!.status).isEqualTo(PaymentStatus.VOIDED)
    }

    @Test
    fun `invalid commands are rejected before any effect`() {
        val other = UUID.randomUUID()
        listOf(
            AuthorizePaymentCommand(meta("VoidPayment"), order, 100, "TRY"),
            AuthorizePaymentCommand(meta("AuthorizePayment", other), order, 100, "TRY"),
            AuthorizePaymentCommand(meta("AuthorizePayment").copy(schemaVersion = 2), order, 100, "TRY"),
            authorize(0),
            AuthorizePaymentCommand(meta("AuthorizePayment"), order, 100, "tl"),
        ).forEach { cmd ->
            assertThatThrownBy { commands.authorize(cmd) }.isInstanceOf(InvalidCommand::class.java)
        }
        assertThat(replies).isEmpty()
        assertThat(inbox.seen).isEmpty()
    }

    internal class InMemoryPayments : PaymentRepository {
        val rows = mutableMapOf<UUID, Payment>()
        val markers = mutableMapOf<UUID, UUID>()
        override fun findVoidMarker(orderId: UUID) = markers[orderId]
        override fun insertVoidMarker(orderId: UUID, id: UUID) {
            check(markers.putIfAbsent(orderId, id) == null)
        }
        override fun findByOrder(orderId: UUID) = rows[orderId]
        override fun insert(payment: Payment) {
            check(rows.putIfAbsent(payment.orderId, payment) == null) { "duplicate order" }
        }
        override fun markRefunded(refunded: Payment): Boolean {
            val current = rows[refunded.orderId] ?: return false
            if (current.status != PaymentStatus.AUTHORIZED) return false
            rows[refunded.orderId] = refunded
            return true
        }
        override fun updateStatus(id: UUID, status: PaymentStatus) {
            val p = rows.values.single { it.id == id }
            rows[p.orderId] = p.copy(status = status)
        }
    }

    internal class InMemoryInbox : Inbox {
        val seen = mutableSetOf<String>()
        override fun record(messageId: UUID, consumer: String) = seen.add("$consumer/$messageId")
    }

    @Test
    fun `authorize and void after a refund change nothing`() {
        commands.authorize(authorize(500))
        val refunded = payments.findByOrder(order)!!.refund(UUID.randomUUID(), "r", Instant.now(clock))
        payments.markRefunded(refunded)

        commands.authorize(authorize(500)) // late retry
        assertThat(replies[1].first).isInstanceOf(PaymentReply.Failed::class.java)
        commands.void(void())
        assertThat((replies[2].first as PaymentReply.Voided).paymentId).isEqualTo(refunded.id)
        assertThat(payments.findByOrder(order)).isEqualTo(refunded)
    }
}
