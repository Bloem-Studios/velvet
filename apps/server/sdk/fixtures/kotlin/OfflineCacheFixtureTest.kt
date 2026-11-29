package app.velvet.sdk

import app.velvet.sdk.models.EffectiveClientPolicy
import com.fasterxml.jackson.module.kotlin.jacksonObjectMapper
import io.kotlintest.shouldBe
import io.kotlintest.shouldThrow
import io.kotlintest.specs.StringSpec
import java.nio.file.Files

class OfflineCacheFixtureTest : StringSpec({
    fun policy() = jacksonObjectMapper().findAndRegisterModules().readValue(
        requireNotNull(javaClass.getResource("/offline-cache-policy.json")), EffectiveClientPolicy::class.java)
    val scope = OfflineScope("https://velvet.example", "production", "actor-a")
    val key = OfflineCacheKey("library-a", "scene-a")
    "durable snapshots survive restart, distinguish staleness, and isolate account server and environment" {
        val root = Files.createTempDirectory("velvet-sdk-cache").toFile()
        try {
            val grant = policy()
            val cache = OfflineCache(scope, FileOfflineCacheStorage(root))
            cache.put(key, OfflineCacheKind.METADATA, byteArrayOf(1, 2, 3), grant, 1000, 2000, 120000)
            val restarted = OfflineCache(scope, FileOfflineCacheStorage(root))
            restarted.get(key, OfflineCacheKind.METADATA, grant, 2000)!!.bytes.map { it.toInt() } shouldBe listOf(1, 2, 3)
            val shortTTL=grant.copy(cacheTtlSeconds=1)
            restarted.get(key,OfflineCacheKind.METADATA,shortTTL,2000) shouldBe null
            restarted.get(key,OfflineCacheKind.METADATA,shortTTL,2000,true)!!.stale shouldBe true
            restarted.get(key, OfflineCacheKind.METADATA, grant, 3001) shouldBe null
            restarted.get(key, OfflineCacheKind.METADATA, grant, 3001, true)!!.stale shouldBe true
            for (other in listOf(scope.copy(account = "actor-b"), scope.copy(server = "https://other.example"), scope.copy(environment = "demo"))) {
                val matching = grant.copy(environment = EffectiveClientPolicy.Environment.valueOf(other.environment))
                OfflineCache(other, FileOfflineCacheStorage(root)).get(key, OfflineCacheKind.METADATA, matching, 2000) shouldBe null
            }
        } finally { root.deleteRecursively() }
    }
    "image denial preserves metadata but expiry clears snapshots without resurrection" {
        val root = Files.createTempDirectory("velvet-sdk-policy").toFile()
        try {
            val grant = policy()
            val cache = OfflineCache(scope, FileOfflineCacheStorage(root))
            cache.put(key, OfflineCacheKind.METADATA, byteArrayOf(1), grant, 1000, 2000, 120000)
            cache.put(key, OfflineCacheKind.ARTWORK, byteArrayOf(9), grant, 1000, 2000, 120000)
            val restricted = grant.copy(revision = 2, rules = grant.rules.copy(imagesAllowed = false))
            cache.get(key, OfflineCacheKind.ARTWORK, restricted, 1100) shouldBe null
            cache.get(key, OfflineCacheKind.ARTWORK, grant, 1200) shouldBe null
            cache.get(key, OfflineCacheKind.METADATA, restricted, 1200)!!.bytes.toList() shouldBe listOf<Byte>(1)
            val otherKey=key.copy(library="library-b")
            cache.put(key,OfflineCacheKind.GALLERY_ARTWORK,byteArrayOf(2),grant,1200,2000,10000)
            cache.put(otherKey,OfflineCacheKind.GALLERY_ARTWORK,byteArrayOf(3),grant,1200,2000,10000)
            val noGalleries=grant.copy(rules=grant.rules.copy(galleriesAllowed=false))
            cache.get(key,OfflineCacheKind.GALLERY_ARTWORK,noGalleries,1300) shouldBe null
            cache.get(otherKey,OfflineCacheKind.GALLERY_ARTWORK,grant,1301)!!.bytes.toList() shouldBe listOf<Byte>(3)
            shouldThrow<OfflineCacheException> {cache.put(key,OfflineCacheKind.METADATA,byteArrayOf(4),grant,1302,2000,10000,isCurrent={false})}.code shouldBe "denied"

            cache.get(key, OfflineCacheKind.METADATA, grant, 60001, true) shouldBe null
            cache.get(key, OfflineCacheKind.METADATA, grant.copy(expiresAt = grant.expiresAt.plusMinutes(1)), 60002, true) shouldBe null
        } finally { root.deleteRecursively() }
    }
    "bounded LRU eviction and terminal retirement persist without losing other entries" {
        val root = Files.createTempDirectory("velvet-sdk-limits").toFile()
        try {
            val grant = policy()
            val cache = OfflineCache(scope, FileOfflineCacheStorage(root), maximumBytes = 5, maximumEntries = 2)
            fun put(id: String, bytes: ByteArray, now: Long) = cache.put(key.copy(resource = id), OfflineCacheKind.METADATA, bytes, grant, now, 2000, 10000)
            put("a", byteArrayOf(1, 2), 1000); put("b", byteArrayOf(3, 4), 1001)
            cache.get(key.copy(resource = "a"), OfflineCacheKind.METADATA, grant, 1002)
            put("c", byteArrayOf(5, 6), 1003)
            cache.get(key.copy(resource = "b"), OfflineCacheKind.METADATA, grant, 1004) shouldBe null
            cache.usage() shouldBe OfflineCacheUsage(4, 2)
            shouldThrow<OfflineCacheException> { put("too-large", ByteArray(6), 1005) }.code shouldBe "capacity"
            cache.usage() shouldBe OfflineCacheUsage(4, 2)
            cache.close()
            shouldThrow<OfflineCacheException> { cache.get(key, OfflineCacheKind.METADATA, grant, 1006) }.code shouldBe "closed"
            shouldThrow<OfflineCacheException> { OfflineCache(scope, FileOfflineCacheStorage(root)).usage() }.code shouldBe "closed"
        } finally { root.deleteRecursively() }
    }
})
