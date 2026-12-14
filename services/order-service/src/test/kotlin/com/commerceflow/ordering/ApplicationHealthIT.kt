package com.commerceflow.ordering

import com.commerceflow.ordering.support.OrderIntegrationTest
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.test.web.client.TestRestTemplate
import org.springframework.http.HttpStatus
import org.springframework.jdbc.core.JdbcTemplate

class ApplicationHealthIT : OrderIntegrationTest() {

    @Autowired
    lateinit var http: TestRestTemplate

    @Autowired
    lateinit var jdbc: JdbcTemplate

    @Test
    fun `liveness and readiness are UP with a database`() {
        listOf("/actuator/health/liveness", "/actuator/health/readiness").forEach { path ->
            val response = http.getForEntity(path, String::class.java)
            assertThat(response.statusCode).isEqualTo(HttpStatus.OK)
            assertThat(response.body).contains("UP")
        }
    }

    @Test
    fun `flyway created the order, saga, outbox and inbox tables`() {
        val count = jdbc.queryForObject(
            "SELECT count(*) FROM information_schema.tables WHERE table_name IN ('outbox', 'inbox', 'orders', 'order_line', 'saga')",
            Int::class.java,
        )
        assertThat(count).isEqualTo(5)
    }
}
