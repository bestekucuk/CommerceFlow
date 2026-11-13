package com.commerceflow.payments.infrastructure.persistence

import com.commerceflow.payments.application.Inbox
import com.commerceflow.payments.domain.DeclineReason
import com.commerceflow.payments.domain.Money
import com.commerceflow.payments.domain.Payment
import com.commerceflow.payments.domain.PaymentRepository
import com.commerceflow.payments.domain.PaymentStatus
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.Timestamp
import java.util.UUID

class JdbcPaymentRepository(private val jdbc: JdbcClient) : PaymentRepository {

    override fun findByOrder(orderId: UUID): Payment? =
        jdbc.sql(
            """
            SELECT id, order_id, amount_minor, currency, status, provider_reference, decline_reason, created_at
            FROM payment WHERE order_id = :orderId FOR UPDATE
            """.trimIndent(),
        )
            .param("orderId", orderId)
            .query { rs, _ ->
                Payment(
                    id = rs.getObject("id", UUID::class.java),
                    orderId = rs.getObject("order_id", UUID::class.java),
                    amount = Money(rs.getLong("amount_minor"), rs.getString("currency").trim()),
                    status = PaymentStatus.valueOf(rs.getString("status")),
                    providerReference = rs.getString("provider_reference"),
                    declineReason = rs.getString("decline_reason")?.let(DeclineReason::valueOf),
                    createdAt = rs.getTimestamp("created_at").toInstant(),
                )
            }
            .optional().orElse(null)

    override fun insert(payment: Payment) {
        jdbc.sql(
            """
            INSERT INTO payment (id, order_id, amount_minor, currency, status, provider_reference, decline_reason, created_at)
            VALUES (:id, :orderId, :amount, :currency, :status, :reference, :reason, :createdAt)
            """.trimIndent(),
        )
            .param("id", payment.id).param("orderId", payment.orderId)
            .param("amount", payment.amount.amountMinor).param("currency", payment.amount.currency)
            .param("status", payment.status.name).param("reference", payment.providerReference)
            .param("reason", payment.declineReason?.name).param("createdAt", Timestamp.from(payment.createdAt))
            .update()
    }

    override fun findVoidMarker(orderId: UUID): UUID? =
        jdbc.sql("SELECT id FROM payment_void_marker WHERE order_id = :orderId")
            .param("orderId", orderId)
            .query(UUID::class.java)
            .optional().orElse(null)

    override fun insertVoidMarker(orderId: UUID, id: UUID) {
        jdbc.sql("INSERT INTO payment_void_marker (order_id, id) VALUES (:orderId, :id)")
            .param("orderId", orderId).param("id", id)
            .update()
    }

    override fun updateStatus(id: UUID, status: PaymentStatus) {
        jdbc.sql("UPDATE payment SET status = :status, updated_at = now() WHERE id = :id")
            .param("id", id).param("status", status.name)
            .update()
    }
}

class JdbcInbox(private val jdbc: JdbcClient) : Inbox {
    override fun record(messageId: UUID, consumer: String): Boolean =
        jdbc.sql("INSERT INTO inbox (message_id, consumer) VALUES (:id, :consumer) ON CONFLICT DO NOTHING")
            .param("id", messageId).param("consumer", consumer)
            .update() == 1
}
