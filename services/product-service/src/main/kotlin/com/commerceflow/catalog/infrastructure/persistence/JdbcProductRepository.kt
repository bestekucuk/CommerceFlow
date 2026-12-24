package com.commerceflow.catalog.infrastructure.persistence

import com.commerceflow.catalog.domain.CategoryId
import com.commerceflow.catalog.domain.DuplicateSku
import com.commerceflow.catalog.domain.Presentation
import com.commerceflow.catalog.domain.Product
import com.commerceflow.catalog.domain.ProductId
import com.commerceflow.catalog.domain.ProductRepository
import com.commerceflow.catalog.domain.ProductStatus
import com.commerceflow.catalog.domain.Sku
import com.commerceflow.catalog.domain.SkuCode
import org.springframework.dao.DuplicateKeyException
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.ResultSet
import java.sql.Timestamp
import java.time.Instant
import java.util.UUID

/** PostgreSQL repository. Joins the caller's transaction; never starts its own. */
class JdbcProductRepository(private val jdbc: JdbcClient) : ProductRepository {

    override fun add(product: Product) {
        jdbc.sql(
            """
            INSERT INTO product (id, name, description, category_id, status, created_at, brand, seller, image_url)
            VALUES (:id, :name, :description, :categoryId, :status, :createdAt, :brand, :seller, :imageUrl)
            """.trimIndent(),
        )
            .param("id", product.id.value)
            .param("name", product.name)
            .param("description", product.description)
            .param("categoryId", product.categoryId?.value)
            .param("status", product.status.name)
            .param("createdAt", Timestamp.from(product.createdAt))
            .param("brand", product.presentation.brand)
            .param("seller", product.presentation.seller)
            .param("imageUrl", product.presentation.imageUrl)
            .update()
        try {
            product.skus.forEachIndexed { position, sku ->
                jdbc.sql("INSERT INTO product_sku (sku, product_id, position, name) VALUES (:sku, :productId, :position, :name)")
                    .param("sku", sku.code.value)
                    .param("productId", product.id.value)
                    .param("position", position)
                    .param("name", sku.name)
                    .update()
            }
        } catch (e: DuplicateKeyException) {
            throw DuplicateSku(product.skus.map { it.code.value })
        }
    }

    override fun page(limit: Int, after: Pair<Instant, ProductId>?, seller: String?): List<Product> {
        val conditions = listOfNotNull(
            "(created_at, id) < (:at, :id)".takeIf { after != null },
            "seller = :seller".takeIf { seller != null },
        )
        val where = if (conditions.isEmpty()) "" else conditions.joinToString(" AND ", prefix = "WHERE ")
        var spec = jdbc.sql("$SELECT $where ORDER BY created_at DESC, id DESC LIMIT :limit").param("limit", limit)
        if (after != null) spec = spec.param("at", Timestamp.from(after.first)).param("id", after.second.value)
        if (seller != null) spec = spec.param("seller", seller)
        val rows = spec.query { rs, _ -> row(rs) }.list()
        if (rows.isEmpty()) return emptyList()
        // all SKUs of the page in one query
        val skus = jdbc.sql("SELECT product_id, sku, name FROM product_sku WHERE product_id = ANY(:ids) ORDER BY product_id, position")
            .param("ids", rows.map { it.id }.toTypedArray())
            .query { rs, _ -> rs.getObject("product_id", UUID::class.java) to Sku(SkuCode(rs.getString("sku")), rs.getString("name")) }
            .list().groupBy({ it.first }, { it.second })
        return rows.map { it.toProduct(skus[it.id].orEmpty()) }
    }

    override fun findById(id: ProductId): Product? {
        val row = jdbc.sql("$SELECT WHERE id = :id").param("id", id.value).query { rs, _ -> row(rs) }.optional().orElse(null) ?: return null
        val skus = jdbc.sql("SELECT sku, name FROM product_sku WHERE product_id = :id ORDER BY position")
            .param("id", id.value)
            .query { rs, _ -> Sku(SkuCode(rs.getString("sku")), rs.getString("name")) }
            .list()
        return row.toProduct(skus)
    }

    private class Row(
        val id: UUID, val name: String, val description: String?, val categoryId: UUID?, val status: String,
        val createdAt: Instant, val presentation: Presentation,
    ) {
        fun toProduct(skus: List<Sku>) = Product.restore(
            ProductId(id), name, description, categoryId?.let(::CategoryId), ProductStatus.valueOf(status), skus, createdAt, presentation,
        )
    }

    private fun row(rs: ResultSet) = Row(
        rs.getObject("id", UUID::class.java), rs.getString("name"), rs.getString("description"),
        rs.getObject("category_id", UUID::class.java), rs.getString("status"), rs.getTimestamp("created_at").toInstant(),
        Presentation(rs.getString("brand"), rs.getString("seller"), rs.getString("image_url")),
    )

    private companion object {
        const val SELECT = "SELECT id, name, description, category_id, status, created_at, brand, seller, image_url FROM product"
    }
}
