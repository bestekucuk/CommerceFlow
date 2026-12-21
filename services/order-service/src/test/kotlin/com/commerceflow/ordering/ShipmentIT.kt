package com.commerceflow.ordering

import com.commerceflow.events.common.EventMetadata
import com.commerceflow.events.shipment.ShipmentCreated
import com.commerceflow.events.shipment.ShipmentCreatedPayload
import com.commerceflow.events.shipment.ShipmentDelivered
import com.commerceflow.events.shipment.ShipmentDeliveredPayload
import com.commerceflow.events.shipment.ShipmentDispatched
import com.commerceflow.events.shipment.ShipmentDispatchedPayload
import com.commerceflow.ordering.support.OrderIntegrationTest
import io.confluent.kafka.serializers.KafkaAvroSerializer
import org.apache.avro.specific.SpecificRecord
import org.apache.kafka.clients.producer.KafkaProducer
import org.apache.kafka.clients.producer.ProducerRecord
import org.apache.kafka.common.serialization.ByteArraySerializer
import org.apache.kafka.common.serialization.StringSerializer
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.resttestclient.TestRestTemplate
import org.springframework.jdbc.core.JdbcTemplate
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

/** Shipment events of shipping-service on real Kafka and PostgreSQL; the test plays shipping-service. */
class ShipmentIT : OrderIntegrationTest() {

    @Autowired lateinit var http: TestRestTemplate
    @Autowired lateinit var jdbc: JdbcTemplate

    private val topic = "cf.shipment.events.v1"
    private val serializer = KafkaAvroSerializer().apply {
        configure(mapOf("schema.registry.url" to "mock://$REGISTRY_SCOPE", "auto.register.schemas" to true,
            "value.subject.name.strategy" to "io.confluent.kafka.serializers.subject.TopicRecordNameStrategy"), false)
    }

    /** An order as the saga leaves it: no saga row, so no deadline touches it. */
    private fun order(status: String = "CONFIRMED"): UUID {
        val id = UUID.randomUUID()
        jdbc.update(
            """INSERT INTO orders (id, idempotency_key, request_hash, quote_id, email, shipping_address, status, total_minor, currency, created_at, updated_at)
               VALUES (?, ?, 'h', ?, 'ada@example.com', '{"name":"Ada","line1":"Istiklal 1","city":"Istanbul","postalCode":"34430","country":"TR"}'::jsonb, ?, 100, 'TRY', now(), now())""",
            id, "ship-" + id.toString().take(12), UUID.randomUUID(), status,
        )
        jdbc.update("INSERT INTO order_line (order_id, line_no, sku, quantity, unit_price_minor) VALUES (?, 1, 'SHOE-42', 1, 100)", id)
        return id
    }

    private fun meta(type: String, order: UUID, eventId: UUID = UUID.randomUUID()) = EventMetadata.newBuilder()
        .setEventId(eventId).setEventType(type).setAggregateType("shipment").setAggregateId(order.toString())
        .setOccurredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).setSchemaVersion(1).setCorrelationId(order.toString())
        .setCausationId(null).setProducer("shipping-service").build()

    /** Sends the event and returns its event id (the key of its inbox row). */
    private fun send(order: UUID, record: SpecificRecord): UUID {
        val m = record.get(0) as EventMetadata
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val r = ProducerRecord(topic, order.toString(), serializer.serialize(topic, record))
            r.headers().add("eventType", m.eventType.toByteArray()).add("id", m.eventId.toString().toByteArray())
            p.send(r).get()
        }
        return m.eventId
    }

    private fun created(order: UUID, shipment: UUID, eventId: UUID = UUID.randomUUID(), carrier: String? = "fake", tracking: String? = "TRK-$shipment") =
        ShipmentCreated.newBuilder().setMetadata(meta("ShipmentCreated", order, eventId))
            .setPayload(ShipmentCreatedPayload.newBuilder().setOrderId(order).setShipmentId(shipment).setCarrier(carrier).setTrackingNumber(tracking).build()).build()

    private fun dispatched(order: UUID, shipment: UUID, carrier: String = "fake", tracking: String = "TRK-$shipment") =
        ShipmentDispatched.newBuilder().setMetadata(meta("ShipmentDispatched", order))
            .setPayload(ShipmentDispatchedPayload.newBuilder().setOrderId(order).setShipmentId(shipment).setCarrier(carrier).setTrackingNumber(tracking)
                .setDispatchedAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).build()).build()

    private fun delivered(order: UUID, shipment: UUID) =
        ShipmentDelivered.newBuilder().setMetadata(meta("ShipmentDelivered", order))
            .setPayload(ShipmentDeliveredPayload.newBuilder().setOrderId(order).setShipmentId(shipment)
                .setDeliveredAt(Instant.now().truncatedTo(ChronoUnit.MILLIS)).build()).build()

    @Suppress("UNCHECKED_CAST")
    private fun shipment(order: UUID): Map<String, Any?>? = http.getForEntity("/v1/orders/$order", Map::class.java).body!!["shipment"] as Map<String, Any?>?

    private fun await(what: String, seconds: Long = 60, cond: () -> Boolean) {
        val deadline = System.nanoTime() + Duration.ofSeconds(seconds).toNanos()
        while (System.nanoTime() < deadline) {
            if (cond()) return
            Thread.sleep(200)
        }
        throw AssertionError("timed out waiting for $what")
    }

    /** The consumer has handled this exact event (its inbox row exists), whatever the outcome. */
    private fun awaitHandled(eventId: UUID) =
        await("inbox row of event $eventId") {
            jdbc.queryForObject("SELECT count(*) FROM inbox WHERE message_id = ? AND consumer = 'order-service.shipment'", Int::class.java, eventId) == 1
        }

    /** Keys of everything in the dead-letter topic now. */
    private fun dltKeys(): Set<String?> = readAll("$topic.order-service.dlt").map { it.key() }.toSet()

    @Test
    fun `created, dispatched and delivered show up on GET, a different order is untouched`() {
        val order = order()
        val other = order()
        val sid = UUID.randomUUID()
        assertThat(shipment(order)).isNull()

        send(order, created(order, sid, carrier = null, tracking = null))
        await("CREATED") { shipment(order)?.get("status") == "CREATED" }
        assertThat(shipment(order)!!["carrier"]).isNull()

        send(order, dispatched(order, sid))
        await("DISPATCHED") { shipment(order)?.get("status") == "DISPATCHED" }
        assertThat(shipment(order)).containsEntry("carrier", "fake").containsEntry("trackingNumber", "TRK-$sid")

        send(order, delivered(order, sid))
        await("DELIVERED") { shipment(order)?.get("status") == "DELIVERED" }
        // carrier and tracking number of the delivery event are empty: the known ones stay
        assertThat(shipment(order)).containsEntry("carrier", "fake").containsEntry("trackingNumber", "TRK-$sid")
        assertThat(shipment(other)).isNull()
        assertThat(http.getForEntity("/v1/orders/$order", Map::class.java).body!!["status"]).isEqualTo("CONFIRMED")
    }

    @Test
    fun `duplicates and a late dispatched change nothing`() {
        val order = order()
        val sid = UUID.randomUUID()
        val eventId = UUID.randomUUID()
        repeat(3) { send(order, created(order, sid, eventId)) }
        send(order, delivered(order, sid))
        val late = send(order, dispatched(order, sid, carrier = "other")) // late: older than DELIVERED
        awaitHandled(late) // same key, same partition: everything sent before it was handled first
        assertThat(shipment(order)!!["status"]).isEqualTo("DELIVERED")
        // the late Dispatched is a new message, but the forward-only rule rejects its status and carrier
        assertThat(shipment(order)!!["carrier"]).isEqualTo("fake")
        assertThat(jdbc.queryForObject("SELECT count(*) FROM inbox WHERE message_id = ?", Int::class.java, eventId)).isEqualTo(1)
    }

    @Test
    fun `delivered without dispatched is accepted`() {
        val order = order()
        send(order, delivered(order, UUID.randomUUID()))
        await("DELIVERED") { shipment(order)?.get("status") == "DELIVERED" }
    }

    @Test
    fun `another shipment id for the same order does not replace the first`() {
        val order = order()
        val first = UUID.randomUUID()
        send(order, created(order, first))
        await("CREATED") { shipment(order) != null }
        awaitHandled(send(order, dispatched(order, UUID.randomUUID())))
        assertThat(shipment(order)).containsEntry("status", "CREATED").containsEntry("trackingNumber", "TRK-$first")
    }

    @Test
    fun `events for an unknown or not confirmed order are acknowledged and ignored`() {
        val pending = order("PENDING")
        val unknown = UUID.randomUUID()
        val ids = listOf(send(pending, created(pending, UUID.randomUUID())), send(unknown, created(unknown, UUID.randomUUID())))
        ids.forEach(::awaitHandled)
        assertThat(shipment(pending)).isNull()
        assertThat(dltKeys()).doesNotContain(pending.toString(), unknown.toString())
    }

    @Test
    fun `an undecodable event goes to the dead-letter topic and the next one is processed`() {
        val poisoned = order()
        KafkaProducer(mapOf<String, Any>("bootstrap.servers" to kafka.bootstrapServers), StringSerializer(), ByteArraySerializer()).use { p ->
            val r = ProducerRecord(topic, poisoned.toString(), "not avro".toByteArray())
            r.headers().add("eventType", "ShipmentCreated".toByteArray())
            p.send(r).get()
        }
        val next = order()
        send(next, created(next, UUID.randomUUID()))
        await("next event processed") { shipment(next) != null }
        await("poison message in the DLT") {
            readAll("$topic.order-service.dlt").any { it.key() == poisoned.toString() && String(it.value()!!) == "not avro" }
        }
        assertThat(shipment(poisoned)).isNull()
    }
}
