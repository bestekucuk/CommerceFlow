package com.commerceflow.customer.support

import com.nimbusds.jose.JWSAlgorithm
import com.nimbusds.jose.JWSHeader
import com.nimbusds.jose.crypto.MACSigner
import com.nimbusds.jose.crypto.RSASSASigner
import com.nimbusds.jose.jwk.JWKSet
import com.nimbusds.jose.jwk.RSAKey
import com.nimbusds.jose.jwk.gen.RSAKeyGenerator
import com.nimbusds.jwt.JWTClaimsSet
import com.nimbusds.jwt.SignedJWT
import com.sun.net.httpserver.HttpServer
import org.springframework.test.context.DynamicPropertyRegistry
import java.net.InetAddress
import java.net.InetSocketAddress
import java.time.Instant
import java.util.Date
import java.util.UUID
import java.util.concurrent.atomic.AtomicInteger

/** A test identity provider: a JWKS endpoint plus tokens signed with its key. */
object TestTokens {
    const val ISSUER = "http://issuer.test/realms/commerceflow"
    private val key: RSAKey = RSAKeyGenerator(2048).keyID("test-key").generate()

    /** Same key id, other key: a forged token. */
    private val foreignKey: RSAKey = RSAKeyGenerator(2048).keyID("test-key").generate()

    /** How often the keys were requested. */
    val fetches = AtomicInteger()

    private val jwks = HttpServer.create(InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0).apply {
        createContext("/certs") { ex ->
            fetches.incrementAndGet()
            val body = JWKSet(key.toPublicJWK()).toString().toByteArray()
            ex.responseHeaders.add("Content-Type", "application/json")
            ex.sendResponseHeaders(200, body.size.toLong())
            ex.responseBody.use { it.write(body) }
        }
        start()
    }

    val jwksUrl get() = "http://127.0.0.1:${jwks.address.port}/certs"

    fun register(registry: DynamicPropertyRegistry) {
        registry.add("commerceflow.auth.issuer") { ISSUER }
        registry.add("commerceflow.auth.jwks-url") { jwksUrl }
    }

    fun token(
        vararg roles: String,
        subject: String = UUID.randomUUID().toString(),
        audience: String = "customer-service",
        issuer: String = ISSUER,
        expiresAt: Instant? = Instant.now().plusSeconds(300),
        forged: Boolean = false,
        keyId: String = "test-key",
        email: String? = "ada@example.com",
        issuedAt: Instant = Instant.now(),
    ): String = SignedJWT(JWSHeader.Builder(JWSAlgorithm.RS256).keyID(keyId).build(), claims(roles, subject, audience, issuer, expiresAt, email, issuedAt))
        .apply { sign(RSASSASigner(if (forged) foreignKey else key)) }.serialize()

    /** Algorithm confusion: HMAC "signed" with the public key, which anybody can do. */
    fun hmacToken(vararg roles: String): String =
        SignedJWT(JWSHeader.Builder(JWSAlgorithm.HS256).keyID("test-key").build(), claims(roles, UUID.randomUUID().toString(), "customer-service", ISSUER, Instant.now().plusSeconds(300)))
            .apply { sign(MACSigner(key.toRSAPublicKey().encoded)) }.serialize()

    private fun claims(roles: Array<out String>, subject: String, audience: String, issuer: String, expiresAt: Instant?, email: String? = null, issuedAt: Instant = Instant.now()) =
        JWTClaimsSet.Builder().subject(subject).audience(audience).issuer(issuer).issueTime(Date.from(issuedAt)).claim("email", email)
            .expirationTime(expiresAt?.let(Date::from)).claim("realm_access", mapOf("roles" to roles.toList())).build()
}
