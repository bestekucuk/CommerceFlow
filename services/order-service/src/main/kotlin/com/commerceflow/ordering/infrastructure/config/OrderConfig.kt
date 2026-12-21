package com.commerceflow.ordering.infrastructure.config

import com.commerceflow.ordering.application.CancelOrder
import com.commerceflow.ordering.application.CancellationTracker
import com.commerceflow.ordering.application.GetOrders
import com.commerceflow.ordering.application.OrderCreation
import com.commerceflow.ordering.application.PlaceOrder
import com.commerceflow.ordering.application.QuoteClient
import com.commerceflow.ordering.application.SagaCoordinator
import com.commerceflow.ordering.application.SagaDeadlines
import com.commerceflow.ordering.application.ShipmentTracker
import com.commerceflow.ordering.domain.CancellationRepository
import com.commerceflow.ordering.domain.InconsistentOrder
import com.commerceflow.ordering.domain.InvalidOrder
import com.commerceflow.ordering.domain.OrderRepository
import com.commerceflow.ordering.domain.SagaRepository
import com.commerceflow.ordering.domain.SagaTimeouts
import com.commerceflow.ordering.infrastructure.messaging.InvalidReply
import com.commerceflow.ordering.infrastructure.messaging.SagaReplyListener
import com.commerceflow.ordering.infrastructure.messaging.ShipmentListener
import com.commerceflow.ordering.infrastructure.outbox.OutboxSagaWriter
import com.commerceflow.ordering.infrastructure.persistence.JdbcCancellationRepository
import com.commerceflow.ordering.infrastructure.persistence.JdbcInbox
import com.commerceflow.ordering.infrastructure.persistence.JdbcOrderRepository
import com.commerceflow.ordering.infrastructure.persistence.JdbcSagaRepository
import com.commerceflow.ordering.infrastructure.pricing.HttpQuoteClient
import tools.jackson.databind.ObjectMapper
import io.confluent.kafka.serializers.KafkaAvroDeserializer
import io.confluent.kafka.serializers.KafkaAvroSerializer
import io.micrometer.core.instrument.MeterRegistry
import org.apache.avro.util.ClassSecurityValidator
import org.apache.kafka.common.TopicPartition
import org.slf4j.LoggerFactory
import org.springframework.beans.factory.annotation.Value
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Configuration
import org.springframework.http.client.JdkClientHttpRequestFactory
import org.springframework.jdbc.core.simple.JdbcClient
import org.springframework.kafka.core.KafkaTemplate
import org.springframework.kafka.listener.DeadLetterPublishingRecoverer
import org.springframework.kafka.listener.DefaultErrorHandler
import org.springframework.scheduling.annotation.EnableScheduling
import org.springframework.scheduling.annotation.Scheduled
import org.springframework.util.backoff.ExponentialBackOff
import org.springframework.web.client.RestClient
import java.net.http.HttpClient
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.concurrent.atomic.AtomicInteger

/** Wires use cases to adapters. Domain and application classes carry no Spring stereotypes. */
@Configuration
@EnableScheduling
class OrderConfig {

    // Avro only loads classes it trusts: its own defaults and our generated contracts, nothing else.
    init {
        ClassSecurityValidator.setGlobal(
            ClassSecurityValidator.composite(ClassSecurityValidator.DEFAULT, { it.name.startsWith("com.commerceflow.events.") }),
        )
    }

    @Bean
    fun clock(): Clock = Clock.tick(Clock.systemUTC(), Duration.ofNanos(1_000))

    @Bean
    fun sagaTimeouts(
        @Value("\${commerceflow.saga.step-timeout}") step: Duration,
        @Value("\${commerceflow.saga.compensation-retry}") retry: Duration,
    ) = SagaTimeouts(step, retry)

    @Bean
    fun orderRepository(jdbc: JdbcClient, json: ObjectMapper): OrderRepository = JdbcOrderRepository(jdbc, json)

    @Bean
    fun cancellationRepository(jdbc: JdbcClient): CancellationRepository = JdbcCancellationRepository(jdbc)

    @Bean
    fun sagaRepository(jdbc: JdbcClient): SagaRepository = JdbcSagaRepository(jdbc)

    @Bean
    fun quoteClient(@Value("\${commerceflow.pricing.url}") pricingUrl: String): QuoteClient {
        val factory = JdkClientHttpRequestFactory(HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(2)).build())
            .apply { setReadTimeout(Duration.ofSeconds(3)) }
        return HttpQuoteClient(RestClient.builder().baseUrl(pricingUrl).requestFactory(factory).build())
    }

    /** Outbox payloads, writer schema PINNED to the generated classes (no auto-register, never "latest"). */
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

    @Bean
    fun avroDeserializer(@Value("\${commerceflow.schema-registry.url}") registryUrl: String): KafkaAvroDeserializer =
        KafkaAvroDeserializer().apply { configure(mapOf("schema.registry.url" to registryUrl, "specific.avro.reader" to true), false) }

    @Bean
    fun outbox(jdbc: JdbcClient, serializer: KafkaAvroSerializer, clock: Clock) = OutboxSagaWriter(jdbc, serializer, clock)

    @Bean
    fun orderCreation(orders: OrderRepository, sagas: SagaRepository, outbox: OutboxSagaWriter, timeouts: SagaTimeouts, clock: Clock) =
        OrderCreation(orders, sagas, outbox, timeouts, clock, OutboxSagaWriter::currentTraceParent)

    @Bean
    fun placeOrder(quotes: QuoteClient, creation: OrderCreation, orders: OrderRepository, clock: Clock) = PlaceOrder(quotes, creation, orders, clock)

    @Bean
    fun getOrders(orders: OrderRepository) = GetOrders(orders)

    @Bean
    fun sagaCoordinator(orders: OrderRepository, sagas: SagaRepository, outbox: OutboxSagaWriter, jdbc: JdbcClient, timeouts: SagaTimeouts, clock: Clock) =
        SagaCoordinator(orders, sagas, outbox, JdbcInbox(jdbc), timeouts, clock)

    @Bean
    fun sagaReplyListener(deserializer: KafkaAvroDeserializer, coordinator: SagaCoordinator, cancellations: CancellationTracker, meters: MeterRegistry) =
        SagaReplyListener(deserializer, coordinator, cancellations, meters)

    @Bean
    fun shipmentTracker(orders: OrderRepository, cancellations: CancellationRepository, jdbc: JdbcClient, clock: Clock) =
        ShipmentTracker(orders, cancellations, JdbcInbox(jdbc), clock)

    @Bean
    fun cancelOrder(
        orders: OrderRepository, cancellations: CancellationRepository, outbox: OutboxSagaWriter, clock: Clock,
        @Value("\${commerceflow.cancellation.lock-timeout:PT2S}") lockTimeout: Duration,
    ) = CancelOrder(orders, cancellations, outbox, clock, lockTimeout)

    @Bean
    fun cancellationTracker(orders: OrderRepository, cancellations: CancellationRepository, outbox: OutboxSagaWriter, jdbc: JdbcClient, clock: Clock) =
        CancellationTracker(orders, cancellations, outbox, JdbcInbox(jdbc), clock)

    @Bean
    fun shipmentListener(deserializer: KafkaAvroDeserializer, tracker: ShipmentTracker, cancellations: CancellationTracker, meters: MeterRegistry) =
        ShipmentListener(deserializer, tracker, cancellations, meters)

    @Bean
    fun cancellationWatch(cancellations: CancellationRepository, clock: Clock, meters: MeterRegistry) = CancellationWatch(cancellations, clock, meters)

    @Bean
    fun sagaDeadlineJob(coordinator: SagaCoordinator, sagas: SagaRepository, clock: Clock, meters: MeterRegistry) =
        SagaDeadlineJob(SagaDeadlines(coordinator, sagas, clock), meters)

    /** Permanent errors -> `<topic>.order-service.dlt`; everything else retried with capped backoff, counted. */
    @Bean
    fun kafkaErrorHandler(template: KafkaTemplate<Any, Any>, meters: MeterRegistry): DefaultErrorHandler {
        val recoverer = DeadLetterPublishingRecoverer(template) { r, _ -> TopicPartition(SagaReplyListener.dltFor(r.topic()), -1) }
        val backOff = ExponentialBackOff(500, 2.0).apply { maxInterval = 30_000 }
        return DefaultErrorHandler(recoverer, backOff).apply {
            addNotRetryableExceptions(InvalidReply::class.java, InvalidOrder::class.java, InconsistentOrder::class.java)
            setRetryListeners({ record, ex, attempt ->
                meters.counter("commerceflow_message_retries", "topic", record.topic()).increment()
                LoggerFactory.getLogger(SagaReplyListener::class.java)
                    .warn("transient failure, retrying topic={} key={} attempt={} error={}", record.topic(), record.key(), attempt, ex?.message)
            })
        }
    }
}

/**
 * Fires saga deadlines (timeouts and compensation retries). Safe with several replicas: each
 * saga is re-checked under its row lock. `commerceflow_saga_stuck` counts sagas whose
 * participants do not answer compensations (ADR-0009, alert on > 0).
 */
class SagaDeadlineJob(private val deadlines: SagaDeadlines, meters: MeterRegistry) {
    private val log = LoggerFactory.getLogger(javaClass)
    private val stuck = AtomicInteger()
    private val failures = meters.counter("commerceflow_saga_deadline_failures")

    init {
        meters.gauge("commerceflow_saga_stuck", stuck)
    }

    @Scheduled(fixedDelayString = "\${commerceflow.saga.poll-interval:PT2S}")
    fun run() {
        try {
            val result = deadlines.run(50)
            if (result.advanced > 0) log.warn("saga deadlines fired count={}", result.advanced)
            failures.increment(result.failed.size.toDouble())
            result.failed.forEach { (orderId, e) -> log.error("saga deadline failed, postponed order={}", orderId, e) }
            stuck.set(deadlines.stuck())
        } catch (e: Exception) {
            log.error("saga deadline run failed", e)
        }
    }
}

/**
 * `commerceflow_cancellations_stuck` counts cancellations that stay open for more than [STUCK_AFTER]:
 * REQUESTED (shipping does not answer) or ACCEPTED without refund or stock return (payment or inventory
 * does not answer). No timeout decides for shipping, because a guess could refund a parcel that left (ADR-0016).
 */
class CancellationWatch(private val cancellations: CancellationRepository, private val clock: Clock, meters: MeterRegistry) {
    private val log = LoggerFactory.getLogger(javaClass)
    private val stuck = AtomicInteger()

    init {
        meters.gauge("commerceflow_cancellations_stuck", stuck)
    }

    @Scheduled(fixedDelayString = "\${commerceflow.cancellation.poll-interval:PT30S}")
    fun run() {
        try {
            stuck.set(cancellations.countStuck(Instant.now(clock) - STUCK_AFTER))
            if (stuck.get() > 0) log.warn("cancellations without an answer for more than {} count={}", STUCK_AFTER, stuck.get())
        } catch (e: Exception) {
            log.error("cancellation watch failed", e)
        }
    }

    companion object {
        val STUCK_AFTER: Duration = Duration.ofMinutes(10)
    }
}
