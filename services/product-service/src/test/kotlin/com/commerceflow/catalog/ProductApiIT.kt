package com.commerceflow.catalog

import com.commerceflow.catalog.support.PostgresIntegrationTest
import com.commerceflow.catalog.support.TestTokens
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.resttestclient.TestRestTemplate
import org.springframework.http.HttpEntity
import org.springframework.http.HttpHeaders
import org.springframework.http.HttpStatus
import org.springframework.http.MediaType
import java.util.UUID

class ProductApiIT : PostgresIntegrationTest() {

    @Autowired
    lateinit var http: TestRestTemplate

    private fun post(body: String, correlationId: String? = null) = http.postForEntity(
        "/v1/products",
        HttpEntity(body, HttpHeaders().apply {
            contentType = MediaType.APPLICATION_JSON
            setBearerAuth(TestTokens.token("catalog-admin"))
            correlationId?.let { set("X-Correlation-Id", it) }
        }),
        Map::class.java,
    )

    private fun uniqueSku() = "SKU-" + UUID.randomUUID().toString().substring(0, 8).uppercase()

    @Test
    fun `POST creates a product, returns 201 with Location, and GET returns it`() {
        val sku = uniqueSku()
        val created = post("""{"name":"Trail Shoe","description":"Light","skus":[{"sku":"$sku","name":"Size 42"}]}""", "it-corr-1")

        assertThat(created.statusCode).isEqualTo(HttpStatus.CREATED)
        assertThat(created.headers.getFirst("X-Correlation-Id")).isEqualTo("it-corr-1")
        val id = created.body!!["id"] as String
        assertThat(created.headers.location.toString()).isEqualTo("/v1/products/$id")
        assertThat(created.body!!["status"]).isEqualTo("DRAFT")

        val fetched = http.getForEntity("/v1/products/$id", Map::class.java)
        assertThat(fetched.statusCode).isEqualTo(HttpStatus.OK)
        assertThat(fetched.body!!["name"]).isEqualTo("Trail Shoe")
        @Suppress("UNCHECKED_CAST")
        assertThat((fetched.body!!["skus"] as List<Map<String, String>>).single()["sku"]).isEqualTo(sku)
    }

    @Test
    fun `a correlation id is generated when the client sends none`() {
        val created = post("""{"name":"Shoe","skus":[{"sku":"${uniqueSku()}","name":"S"}]}""")
        assertThat(created.headers.getFirst("X-Correlation-Id")).isNotBlank()
    }

    @Test
    fun `missing fields return 400 problem details`() {
        val response = post("""{"name":"Shoe"}""")
        assertThat(response.statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
        assertThat(response.headers.contentType.toString()).contains("application/problem+json")
        assertThat(response.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/invalid-request")
    }

    @Test
    fun `business rule violations return 422`() {
        val response = post("""{"name":"Shoe","skus":[{"sku":"bad sku","name":"S"}]}""")
        assertThat(response.statusCode).isEqualTo(HttpStatus.UNPROCESSABLE_CONTENT)
        assertThat(response.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/invalid-product")
    }

    @Test
    fun `a SKU used by another product returns 409`() {
        val sku = uniqueSku()
        assertThat(post("""{"name":"A","skus":[{"sku":"$sku","name":"S"}]}""").statusCode).isEqualTo(HttpStatus.CREATED)
        val second = post("""{"name":"B","skus":[{"sku":"$sku","name":"S"}]}""")
        assertThat(second.statusCode).isEqualTo(HttpStatus.CONFLICT)
        assertThat(second.body!!["type"]).isEqualTo("https://commerceflow.dev/problems/duplicate-sku")
    }

    @Test
    fun `GET lists products newest first with keyset pagination`() {
        val names = (1..3).map { i -> "List Shoe $i ${UUID.randomUUID()}".also { post("""{"name":"$it","skus":[{"sku":"${uniqueSku()}","name":"Size $i"}]}""") } }

        val first = http.getForEntity("/v1/products?limit=2", Map::class.java)
        assertThat(first.statusCode).isEqualTo(HttpStatus.OK)
        val items = first.body!!["items"] as List<*>
        assertThat(items).hasSize(2)
        assertThat((items[0] as Map<*, *>)["name"]).isEqualTo(names[2])
        assertThat((items[0] as Map<*, *>)["skus"] as List<*>).hasSize(1)
        val cursor = first.body!!["nextCursor"] as String

        val second = http.getForEntity("/v1/products?limit=2&cursor=$cursor", Map::class.java).body!!
        assertThat(((second["items"] as List<*>)[0] as Map<*, *>)["name"]).isEqualTo(names[0])

        assertThat(http.getForEntity("/v1/products?limit=0", Map::class.java).statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
        assertThat(http.getForEntity("/v1/products?cursor=nope", Map::class.java).statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
        val hugeCursor = java.util.Base64.getUrlEncoder().encodeToString("99999999999999.0.${UUID.randomUUID()}".toByteArray())
        assertThat(http.getForEntity("/v1/products?cursor=$hugeCursor", Map::class.java).statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
    }

    @Test
    fun `brand, seller and photo are stored, and the list can be limited to one seller`() {
        val seller = "Shop ${UUID.randomUUID()}"
        val ids = (1..3).map {
            val created = post("""{"name":"Pump $it","brand":"Maison","seller":"$seller","imageUrl":"/catalog/pump-$it.jpg","skus":[{"sku":"${uniqueSku()}","name":"38"}]}""")
            assertThat(created.statusCode).isEqualTo(HttpStatus.CREATED)
            created.body!!["id"] as String
        }
        post("""{"name":"Other","skus":[{"sku":"${uniqueSku()}","name":"S"}]}""")

        val fetched = http.getForEntity("/v1/products/${ids[0]}", Map::class.java).body!!
        assertThat(fetched["brand"]).isEqualTo("Maison")
        assertThat(fetched["seller"]).isEqualTo(seller)
        assertThat(fetched["imageUrl"]).isEqualTo("/catalog/pump-1.jpg")

        val first = http.getForEntity("/v1/products?limit=2&seller={s}", Map::class.java, seller).body!!
        val second = http.getForEntity("/v1/products?limit=2&seller={s}&cursor={c}", Map::class.java, seller, first["nextCursor"] as String).body!!
        assertThat(((first["items"] as List<*>) + (second["items"] as List<*>)).map { (it as Map<*, *>)["id"] }).isEqualTo(ids.reversed())
        assertThat(second["nextCursor"]).isNull()
        assertThat(http.getForEntity("/v1/products?seller=", Map::class.java).statusCode).isEqualTo(HttpStatus.BAD_REQUEST)
    }

    @Test
    fun `a photo outside the store's own catalog folder is refused`() {
        listOf("https://evil.test/x.jpg", "/catalog/../x.jpg", "javascript:alert(1)", "/catalog/x.svg").forEach {
            val response = post("""{"name":"Shoe","imageUrl":"$it","skus":[{"sku":"${uniqueSku()}","name":"S"}]}""")
            assertThat(response.statusCode).describedAs(it).isEqualTo(HttpStatus.UNPROCESSABLE_CONTENT)
        }
    }

    @Test
    fun `unknown product returns 404`() {
        val response = http.getForEntity("/v1/products/${UUID.randomUUID()}", Map::class.java)
        assertThat(response.statusCode).isEqualTo(HttpStatus.NOT_FOUND)
    }
}
