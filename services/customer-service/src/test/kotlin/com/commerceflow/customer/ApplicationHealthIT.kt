package com.commerceflow.customer

import com.commerceflow.customer.support.CustomerIntegrationTest
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.resttestclient.TestRestTemplate
import org.springframework.http.HttpStatus

class ApplicationHealthIT : CustomerIntegrationTest() {

    @Autowired lateinit var http: TestRestTemplate

    @Test
    fun `liveness and readiness are UP with a database`() {
        listOf("/actuator/health/liveness", "/actuator/health/readiness").forEach { path ->
            val response = http.getForEntity(path, String::class.java)
            assertThat(response.statusCode).isEqualTo(HttpStatus.OK)
            assertThat(response.body).contains("UP")
        }
    }
}
