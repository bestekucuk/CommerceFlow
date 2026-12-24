package com.commerceflow.catalog.presentation

import com.commerceflow.catalog.application.CreateProduct
import com.commerceflow.catalog.application.CreateProductCommand
import com.commerceflow.catalog.application.GetProduct
import com.commerceflow.catalog.domain.Presentation
import com.commerceflow.catalog.domain.Product
import jakarta.servlet.http.HttpServletRequest
import org.slf4j.LoggerFactory
import org.springframework.http.ResponseEntity
import org.springframework.web.bind.annotation.GetMapping
import org.springframework.web.bind.annotation.PathVariable
import org.springframework.web.bind.annotation.PostMapping
import org.springframework.web.bind.annotation.RequestBody
import org.springframework.web.bind.annotation.RequestMapping
import org.springframework.web.bind.annotation.RequestParam
import org.springframework.web.bind.annotation.RestController
import java.net.URI
import java.time.Instant
import java.util.Base64
import java.util.UUID

data class CreateProductRequest(
    val name: String?,
    val description: String? = null,
    val categoryId: UUID? = null,
    val skus: List<SkuRequest>?,
    val brand: String? = null,
    val seller: String? = null,
    val imageUrl: String? = null,
) {
    data class SkuRequest(val sku: String?, val name: String?)
}

data class ProductResponse(
    val id: UUID,
    val name: String,
    val description: String?,
    val categoryId: UUID?,
    val brand: String?,
    val seller: String?,
    val imageUrl: String?,
    val status: String,
    val skus: List<SkuResponse>,
    val createdAt: Instant,
) {
    data class SkuResponse(val sku: String, val name: String)

    companion object {
        fun of(p: Product) = ProductResponse(
            id = p.id.value, name = p.name, description = p.description, categoryId = p.categoryId?.value,
            brand = p.presentation.brand, seller = p.presentation.seller, imageUrl = p.presentation.imageUrl,
            status = p.status.name, skus = p.skus.map { SkuResponse(it.code.value, it.name) }, createdAt = p.createdAt,
        )
    }
}

/** Catalog API (contracts/openapi/product-service.v1.yaml). Access rules: SecurityConfig. */
@RestController
@RequestMapping("/v1/products")
class ProductController(private val createProduct: CreateProduct, private val getProduct: GetProduct) {
    private val log = LoggerFactory.getLogger(javaClass)

    @PostMapping
    fun create(@RequestBody body: CreateProductRequest, request: HttpServletRequest): ResponseEntity<ProductResponse> {
        val skus = body.skus ?: throw InvalidRequest("skus is required")
        val product = createProduct.handle(
            CreateProductCommand(
                name = body.name ?: throw InvalidRequest("name is required"),
                description = body.description,
                categoryId = body.categoryId,
                skus = skus.map {
                    CreateProductCommand.SkuInput(
                        it.sku ?: throw InvalidRequest("skus[].sku is required"),
                        it.name ?: throw InvalidRequest("skus[].name is required"),
                    )
                },
                correlationId = CorrelationIdFilter.current(request),
                brand = body.brand,
                seller = body.seller,
                imageUrl = body.imageUrl,
            ),
        )
        log.info("product created productId={} skus={}", product.id.value, product.skus.size)
        return ResponseEntity.created(URI.create("/v1/products/${product.id.value}")).body(ProductResponse.of(product))
    }

    @GetMapping
    fun list(
        @RequestParam(defaultValue = "20") limit: Int,
        @RequestParam(required = false) cursor: String?,
        @RequestParam(required = false) seller: String?,
    ): ProductPage {
        if (seller != null && (seller.isBlank() || seller.length > Presentation.MAX_LABEL)) throw InvalidRequest("seller must be 1..${Presentation.MAX_LABEL} characters")
        if (limit !in 1..GetProduct.MAX_PAGE) throw InvalidRequest("limit must be 1..${GetProduct.MAX_PAGE}")
        val after = cursor?.let(::decodeCursor)
        val items = getProduct.page(limit, after, seller)
        val next = if (items.size == limit) items.last().let { encodeCursor(it.createdAt, it.id.value) } else null
        return ProductPage(items.map(ProductResponse::of), next)
    }

    private fun encodeCursor(at: Instant, id: UUID) =
        Base64.getUrlEncoder().withoutPadding().encodeToString("${at.epochSecond}.${at.nano}.$id".toByteArray())

    private fun decodeCursor(c: String): Pair<Instant, UUID> = try {
        val (s, n, id) = String(Base64.getUrlDecoder().decode(c)).split(".", limit = 3)
        require(s.toLong() in 0..253_402_300_799L && n.toInt() in 0..999_999_999) // up to 9999-12-31
        Instant.ofEpochSecond(s.toLong(), n.toLong()) to UUID.fromString(id)
    } catch (e: Exception) {
        throw InvalidRequest("invalid cursor")
    }

    @GetMapping("/{id}")
    fun get(@PathVariable id: UUID): ResponseEntity<ProductResponse> =
        getProduct.handle(id)?.let { ResponseEntity.ok(ProductResponse.of(it)) } ?: throw ProductNotFound(id)
}

data class ProductPage(val items: List<ProductResponse>, val nextCursor: String?)

class InvalidRequest(message: String) : RuntimeException(message)
class ProductNotFound(val id: UUID) : RuntimeException("Product $id not found")
