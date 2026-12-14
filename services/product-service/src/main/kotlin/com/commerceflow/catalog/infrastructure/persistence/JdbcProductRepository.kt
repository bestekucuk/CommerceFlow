package com.commerceflow.catalog.infrastructure.persistence

import com.commerceflow.catalog.domain.CategoryId
import com.commerceflow.catalog.domain.DuplicateSku
import com.commerceflow.catalog.domain.Product
import com.commerceflow.catalog.domain.ProductId
import com.commerceflow.catalog.domain.ProductRepository
import com.commerceflow.catalog.domain.ProductStatus
import com.commerceflow.catalog.domain.Sku
import com.commerceflow.catalog.domain.SkuCode
import org.springframework.dao.DuplicateKeyException
import org.springframework.jdbc.core.simple.JdbcClient
import java.sql.Timestamp
import java.util.UUID

/** PostgreSQL repository. Joins the caller's transaction; never starts its own. */
class JdbcProductRepository(private val jdbc: JdbcClient) : ProductRepository {

    override fun add(product: Product) {
        jdbc.sql(
            """
            INSERT INTO product (id, name, description, category_id, status, created_at)
            VALUES (:id, :name, :description, :categoryId, :status, :createdAt)
            """.trimIndent(),
        )
            .param("id", product.id.value)
            .param("name", product.name)
            .param("description", product.description)
            .param("categoryId", product.categoryId?.value)
            .param("status", product.status.name)
            .param("createdAt", Timestamp.from(product.createdAt))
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

    override fun page(limit: Int, after: Pair<java.time.Instant, ProductId>?): List<Product> {
        data class Row(val id: UUID, val name: String, val description: String?, val categoryId: UUID?, val status: String, val createdAt: java.time.Instant)
        val select = "SELECT id, name, description, category_id, status, created_at FROM product"
        val spec = if (after == null) {
            jdbc.sql("$select ORDER BY created_at DESC, id DESC LIMIT :limit")
        } else {
            jdbc.sql("$select WHERE (created_at, id) < (:at, :id) ORDER BY created_at DESC, id DESC LIMIT :limit")
                .param("at", Timestamp.from(after.first)).param("id", after.second.value)
        }
        val rows = spec.param("limit", limit).query { rs, _ ->
            Row(rs.getObject("id", UUID::class.java), rs.getString("name"), rs.getString("description"),
                rs.getObject("category_id", UUID::class.java), rs.getString("status"), rs.getTimestamp("created_at").toInstant())
        }.list()
        if (rows.isEmpty()) return emptyList()
        // all SKUs of the page in one query
        val skus = jdbc.sql("SELECT product_id, sku, name FROM product_sku WHERE product_id = ANY(:ids) ORDER BY product_id, position")
            .param("ids", rows.map { it.id }.toTypedArray())
            .query { rs, _ -> rs.getObject("product_id", UUID::class.java) to Sku(SkuCode(rs.getString("sku")), rs.getString("name")) }
            .list().groupBy({ it.first }, { it.second })
        return rows.map { r ->
            Product.restore(ProductId(r.id), r.name, r.description, r.categoryId?.let(::CategoryId), ProductStatus.valueOf(r.status),
                skus[r.id].orEmpty(), r.createdAt)
        }
    }

    override fun findById(id: ProductId): Product? {
        val row = jdbc.sql("SELECT name, description, category_id, status, created_at FROM product WHERE id = :id")
            .param("id", id.value)
            .query { rs, _ ->
                listOf(
                    rs.getString("name"), rs.getString("description"), rs.getObject("category_id", UUID::class.java),
                    rs.getString("status"), rs.getTimestamp("created_at").toInstant(),
                )
            }
            .optional()
            .orElse(null) ?: return null
        val skus = jdbc.sql("SELECT sku, name FROM product_sku WHERE product_id = :id ORDER BY position")
            .param("id", id.value)
            .query { rs, _ -> Sku(SkuCode(rs.getString("sku")), rs.getString("name")) }
            .list()
        return Product.restore(
            id = id,
            name = row[0] as String,
            description = row[1] as String?,
            categoryId = (row[2] as UUID?)?.let(::CategoryId),
            status = ProductStatus.valueOf(row[3] as String),
            skus = skus,
            createdAt = row[4] as java.time.Instant,
        )
    }
}
