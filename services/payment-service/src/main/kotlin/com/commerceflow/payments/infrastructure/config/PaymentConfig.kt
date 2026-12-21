package com.commerceflow.payments.infrastructure.config

import com.commerceflow.payments.application.InvalidCommand
import com.commerceflow.payments.application.OrderCancellations
import com.commerceflow.payments.application.PaymentCommands
import com.commerceflow.payments.domain.PaymentProvider
import com.commerceflow.payments.infrastructure.messaging.MessageDecoding
import com.commerceflow.payments.infrastructure.messaging.OrderEventListener
import com.commerceflow.payments.infrastructure.messaging.PaymentCommandListener
import com.commerceflow.payments.infrastructure.outbox.OutboxPaymentReplyPublisher
import com.commerceflow.payments.infrastructure.persistence.JdbcInbox
import com.commerceflow.payments.infrastructure.persistence.JdbcPaymentRepository
import com.commerceflow.payments.infrastructure.provider.FakePaymentProvider
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.confluent.kafka.serializers.KafkaAvroSerializer
import io.micrometer.core.instrument.MeterRegistry
import org.apache.avro.util.ClassSecurityValidator
import org.apache.kafka.common.TopicPartition
import org.slf4j.LoggerFactory
import org.springframework.beans.factory.annotation.Value
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Configuration
import org.springframework.core.env.Environment
import org.springframework.core.env.Profiles
import org.springframework.jdbc.core.simple.JdbcClient
import org.springframework.kafka.core.KafkaTemplate
import org.springframework.kafka.listener.DeadLetterPublishingRecoverer
import org.springframework.kafka.listener.DefaultErrorHandler
import org.springframework.util.backoff.ExponentialBackOff
import java.time.Clock
import java.time.Duration

/** Wires use cases to adapters. Domain and application classes carry no Spring stereotypes. */
@Configuration
class PaymentConfig {

    // Avro only loads classes it trusts: its own defaults and our generated contracts, nothing else.
    init {
        ClassSecurityValidator.setGlobal(
            ClassSecurityValidator.composite(ClassSecurityValidator.DEFAULT, { it.name.startsWith("com.commerceflow.events.") }),
        )
    }

    @Bean
    fun clock(): Clock = Clock.tick(Clock.systemUTC(), Duration.ofNanos(1_000))

    /** ADR-0013: the fake provider may only run locally or in tests. */
    @Bean
    fun paymentProvider(@Value("\${commerceflow.payment.provider}") provider: String, env: Environment): PaymentProvider =
        when (provider) {
            "fake" -> {
                check(env.acceptsProfiles(Profiles.of("local", "test"))) {
                    "PAYMENT_PROVIDER=fake is only allowed with the 'local' or 'test' profile (ADR-0013)"
                }
                FakePaymentProvider()
            }
            else -> error("unknown payment provider '$provider' (CF-016 adds a real one)")
        }

    /**
     * Outbox payloads in the Confluent wire format, writer schema PINNED to the generated
     * classes (looked up by content, never auto-registered, never "latest").
     */
    @Bean
    fun avroSerializer(@Value("\${commerceflow.schema-registry.url}") registryUrl: String): KafkaAvroSerializer =
        KafkaAvroSerializer().apply {
            configure(
                mapOf(
                    "schema.registry.url" to registryUrl,
                    "auto.register.schemas" to false,
                    "use.latest.version" to false,
                    "avro.remove.java.properties" to true,
                    "value.subject.name.strategy" to "io.confluent.kafka.serializers.subject.TopicRecordNameStrategy",
                ),
                false,
            )
        }

    /** Commands are read with the writer schema from the registry into the generated classes. */
    @Bean
    fun avroDeserializer(@Value("\${commerceflow.schema-registry.url}") registryUrl: String): KafkaAvroDeserializer =
        KafkaAvroDeserializer().apply {
            configure(mapOf("schema.registry.url" to registryUrl, "specific.avro.reader" to true), false)
        }

    @Bean
    fun paymentCommands(jdbc: JdbcClient, provider: PaymentProvider, serializer: KafkaAvroSerializer, clock: Clock) =
        PaymentCommands(
            JdbcPaymentRepository(jdbc), provider, JdbcInbox(jdbc),
            OutboxPaymentReplyPublisher(jdbc, serializer, clock), clock,
        )

    @Bean
    fun orderCancellations(jdbc: JdbcClient, provider: PaymentProvider, serializer: KafkaAvroSerializer, clock: Clock) =
        OrderCancellations(
            JdbcPaymentRepository(jdbc), provider, JdbcInbox(jdbc),
            OutboxPaymentReplyPublisher(jdbc, serializer, clock), clock,
        )

    @Bean
    fun messageDecoding(deserializer: KafkaAvroDeserializer) = MessageDecoding(deserializer)

    @Bean
    fun paymentCommandListener(decoding: MessageDecoding, commands: PaymentCommands, meters: MeterRegistry) =
        PaymentCommandListener(decoding, commands, meters)

    @Bean
    fun orderEventListener(decoding: MessageDecoding, cancellations: OrderCancellations, meters: MeterRegistry) =
        OrderEventListener(decoding, cancellations, meters)

    /**
     * Permanent errors go to `<topic>.payment-service.dlt` with the original bytes and
     * diagnostic headers; everything else is retried with capped exponential backoff,
     * without ever skipping the record (ordering per order is kept).
     */
    @Bean
    fun kafkaErrorHandler(template: KafkaTemplate<Any, Any>, meters: MeterRegistry): DefaultErrorHandler {
        val recoverer = DeadLetterPublishingRecoverer(template) { r, _ -> TopicPartition(PaymentCommandListener.dltFor(r.topic()), -1) }
        val backOff = ExponentialBackOff(500, 2.0).apply { maxInterval = 30_000 }
        return DefaultErrorHandler(recoverer, backOff).apply {
            addNotRetryableExceptions(InvalidCommand::class.java)
            // a record that keeps failing blocks its partition: make that visible (alert on it, CF-079)
            setRetryListeners({ record, ex, attempt ->
                meters.counter("commerceflow_message_retries", "topic", record.topic()).increment()
                LoggerFactory.getLogger(PaymentCommandListener::class.java)
                    .warn("transient failure, retrying topic={} key={} attempt={} error={}", record.topic(), record.key(), attempt, ex?.message)
            })
        }
    }
}
