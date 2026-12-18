package com.commerceflow.ordering.infrastructure

import com.commerceflow.ordering.infrastructure.config.SecurityConfig
import com.commerceflow.ordering.support.TestTokens
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import org.springframework.security.oauth2.jwt.BadJwtException

class JwtDecoderTest {

    @Test
    fun `refuses tokens while the keys cannot be loaded`() {
        val decoder = SecurityConfig().jwtDecoder(TestTokens.ISSUER, "http://127.0.0.1:1/certs")
        assertThatThrownBy { decoder.decode(TestTokens.token("customer")) }.isInstanceOf(BadJwtException::class.java)
    }

    @Test
    fun `made-up key ids do not flood the identity provider`() {
        val decoder = SecurityConfig().jwtDecoder(TestTokens.ISSUER, TestTokens.jwksUrl)
        decoder.decode(TestTokens.token("customer"))
        val before = TestTokens.fetches.get()
        repeat(20) { i ->
            assertThatThrownBy { decoder.decode(TestTokens.token("customer", keyId = "made-up-$i")) }.isInstanceOf(BadJwtException::class.java)
        }
        assertThat(TestTokens.fetches.get() - before).isLessThanOrEqualTo(2)
        decoder.decode(TestTokens.token("customer")) // known keys keep working
    }
}
