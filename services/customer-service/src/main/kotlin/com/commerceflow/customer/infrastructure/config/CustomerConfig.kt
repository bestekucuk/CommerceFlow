package com.commerceflow.customer.infrastructure.config

import com.commerceflow.customer.application.CustomerEventPublisher
import com.commerceflow.customer.application.CustomerRepository
import com.commerceflow.customer.application.Customers
import com.commerceflow.customer.infrastructure.outbox.OutboxCustomerEventPublisher
import com.commerceflow.customer.infrastructure.persistence.JdbcCustomerRepository
import io.confluent.kafka.serializers.KafkaAvroSerializer
import org.apache.avro.util.ClassSecurityValidator
import org.springframework.beans.factory.annotation.Value
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Configuration
import org.springframework.jdbc.core.simple.JdbcClient

/** Wires use cases to adapters. Domain and application classes carry no Spring stereotypes. */
@Configuration
class CustomerConfig {

    // Avro only loads classes it trusts: its own defaults and our generated contracts.
    init {
        ClassSecurityValidator.setGlobal(
            ClassSecurityValidator.composite(ClassSecurityValidator.DEFAULT, { it.name.startsWith("com.commerceflow.events.") }),
        )
    }

    @Bean
    fun customerRepository(jdbc: JdbcClient): CustomerRepository = JdbcCustomerRepository(jdbc)

    /**
     * Writes with exactly the schema this service was built with, which the pipeline must have
     * registered; the Java-only schema properties are left out because the contract has none.
     */
    @Bean
    fun avroSerializer(@Value("\${commerceflow.schema-registry.url}") registryUrl: String) = KafkaAvroSerializer().apply {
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
    fun customerEvents(jdbc: JdbcClient, serializer: KafkaAvroSerializer): CustomerEventPublisher = OutboxCustomerEventPublisher(jdbc, serializer)

    @Bean
    fun customers(repository: CustomerRepository, events: CustomerEventPublisher) = Customers(repository, events)
}
