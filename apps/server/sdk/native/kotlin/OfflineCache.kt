package app.velvet.sdk

import app.velvet.sdk.models.EffectiveClientPolicy
import com.fasterxml.jackson.module.kotlin.jacksonObjectMapper
import com.fasterxml.jackson.module.kotlin.readValue
import java.io.File
import java.net.URI
import java.util.UUID

/** This identity comes from the authenticated session; account is never a credential. */
data class OfflineScope(val server: String, val environment: String, val account: String)
/** The server account one offline session belongs to: `EffectiveClientPolicy.accountId`,
 * the same value as the offline authorization context's `subject` and a playback grant's
 * `sub` (64 lowercase hex). Only an authenticated source binds it: the account id the app
 * passes to [OfflineAccountSession], or the offline context pinned through the authenticated
 * connection. A policy never binds it; a policy only matches it. The session keeps the binding
 * in its own storage document and restores it before any store is used.
 *
 * A session's pin is strict: while unbound it refuses every policy, so nothing account-scoped
 * runs until an authenticated identity is supplied. A pin made with the public constructor (a
 * store used on its own) is lenient: unbound, it accepts policies as before. */
class OfflineAccountPin internal constructor(internal val strict: Boolean) {
    constructor() : this(false)
    @Volatile private var bound: String? = null
    @Volatile private var durable = false
    /** Keeps a new binding durable; set by the session. */
    @Volatile internal var persist: ((String)->Unit)? = null
    val accountId: String? get() = bound
    /** Binds [id] (from an authenticated source) when nothing is bound. True when [id] is the bound account. */
    @Synchronized internal fun bind(id: String): Boolean {
        if (!valid(id)) return false
        if (bound == null) bound = id
        return bound == id
    }
    /** Binds like [bind] and makes the binding durable before returning; a binding whose
     * earlier write failed is written again. */
    internal fun bindDurably(id: String): Boolean {
        if (!bind(id)) return false
        ensureDurable()
        return true
    }
    /** Writes the binding if it is bound but not yet durably stored. Retried by every
     * [bindDurably] and `enforcePolicy` until a write succeeds. */
    internal fun ensureDurable() {
        val id: String; val write: (String)->Unit
        synchronized(this) { id = bound ?: return; write = persist ?: return; if (durable) return }
        write(id)
        markDurable()
    }
    @Synchronized internal fun markDurable() { durable = true }
    /** Whether [policy] may speak for this account. Never binds. */
    @Synchronized internal fun admits(policy: EffectiveClientPolicy): Boolean {
        val current = bound ?: return !strict && (policy.accountId?.let(::valid) ?: true)
        return policy.accountId == current
    }
    internal companion object { fun valid(value: String) = value.matches(Regex("[0-9a-f]{64}")) }
}

/** The session's durable account binding: one small document in the session's storage scope,
 * independent of downloads, so a storage denial that drops the pinned context keeps it. */
internal class OfflineAccountBinding(scope: OfflineScope, private val storage: OfflineDocumentStorage) {
    private data class Record(val version: Int = 1, val accountId: String)
    private val mapper = jacksonObjectMapper()
    private val name: String
    init {
        val uri = runCatching { URI(scope.server) }.getOrElse { throw OfflineStorageException("invalid") }
        if (uri.scheme?.lowercase() !in listOf("http", "https") || uri.host.isNullOrEmpty() || uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null ||
            scope.account.isEmpty() || scope.account.length > 2048 || scope.environment !in listOf("production", "demo")) throw OfflineStorageException("invalid")
        val port = if (uri.scheme.equals("https", true) && uri.port == 443 || uri.scheme.equals("http", true) && uri.port == 80) -1 else uri.port
        val server = URI(uri.scheme.lowercase(), null, uri.host.lowercase(), port, uri.path.trimEnd('/'), null, null).toASCIIString()
        name = mapper.writeValueAsString(listOf(server, scope.environment, scope.account))
    }
    private fun decode(data: ByteArray): String {
        val record = runCatching { mapper.readValue<Record>(data) }.getOrElse { throw OfflineStorageException("corrupt") }
        if (record.version != 1 || !OfflineAccountPin.valid(record.accountId)) throw OfflineStorageException("corrupt")
        return record.accountId
    }
    fun read(): String? = storage.read(name, "account").data?.let(::decode)
    /** Writes the binding; a different stored account is an error, never overwritten. */
    fun write(accountId: String) {
        repeat(8) {
            val current = storage.read(name, "account")
            if (current.data != null) {
                if (decode(current.data) != accountId) throw OfflineStorageException("denied")
                return
            }
            if (storage.replace(name, "account", current.revision, mapper.writeValueAsBytes(Record(accountId = accountId)), emptyMap(), emptySet())) return
        }
        throw OfflineStorageException("corrupt")
    }
}
data class OfflineCacheKey(val library: String, val resource: String, val variant: String = "")
enum class OfflineCacheKind { METADATA, ARTWORK, GALLERY_METADATA, GALLERY_ARTWORK }
data class OfflineCacheEntry(val key: String, val kind: OfflineCacheKind, val payload: String, val size: Long, val storedAt: Long, val freshUntil: Long, val retainUntil: Long, var accessedAt: Long)
data class OfflineCacheDocument(val version: Int, val scope: OfflineScope, val entries: List<OfflineCacheEntry>, val retired: Boolean = false)
data class OfflineCacheSnapshot(val revision: Long, val document: OfflineCacheDocument?)
interface OfflineCacheStorage {
    fun read(scope: String): OfflineCacheSnapshot
    fun replace(scope: String, revision: Long, document: OfflineCacheDocument, payloads: Map<String, ByteArray>): Boolean
    fun payload(scope: String, id: String): ByteArray?
}
class OfflineCacheException(val code: String) : IllegalStateException("Offline cache: $code")
data class OfflineCacheRead(val bytes: ByteArray, val stale: Boolean, val storedAt: Long)
data class OfflineCacheUsage(val bytes: Long, val entries: Int)

/** Cache documents use the same account-scoped transactional storage as sync. */
class FileOfflineCacheStorage(root: File, maximumDocumentBytes: Long = 32L * 1024 * 1024) : OfflineCacheStorage by OfflineDocumentCacheStorage(FileOfflineStorage(root,maximumDocumentBytes))
class OfflineDocumentCacheStorage(private val storage: OfflineDocumentStorage) : OfflineCacheStorage {
    private val mapper = jacksonObjectMapper()
    override fun read(scope: String): OfflineCacheSnapshot {
        val record = storage.read(scope, "cache")
        val document = record.data?.let { try { mapper.readValue<OfflineCacheDocument>(it) } catch (_: Exception) { throw OfflineCacheException("corrupt") } }
        return OfflineCacheSnapshot(record.revision, document)
    }
    override fun replace(scope: String, revision: Long, document: OfflineCacheDocument, payloads: Map<String, ByteArray>): Boolean =
        storage.replace(scope, "cache", revision, mapper.writeValueAsBytes(document), payloads, document.entries.map { it.payload }.toSet())
    override fun payload(scope: String, id: String): ByteArray? = storage.payload(scope, "cache", id)
}

/** No cached policy is ever accepted as current authorization. */
/** [account] is the session's account pin; a policy for another account allows nothing. */
class OfflineCache(scope: OfflineScope, private val storage: OfflineCacheStorage, private val maximumBytes: Long = 64L * 1024 * 1024, private val maximumEntries: Int = 2000,
    private val account: OfflineAccountPin? = null) {
    private val mapper = jacksonObjectMapper()
    private val scope: OfflineScope
    private val name: String
    @Volatile private var retired = false
    init {
        val uri = runCatching { URI(scope.server) }.getOrElse { throw OfflineCacheException("invalid") }
        if (uri.scheme?.lowercase() !in listOf("http", "https") || uri.host.isNullOrBlank() || uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null ||
            scope.environment !in listOf("production", "demo") || scope.account.isBlank() || scope.account.length > 2048 || maximumBytes !in 1..1_073_741_824L || maximumEntries !in 1..100_000) throw OfflineCacheException("invalid")
        val port = if ((uri.scheme.equals("https", true) && uri.port == 443) || (uri.scheme.equals("http", true) && uri.port == 80)) -1 else uri.port
        this.scope = scope.copy(server = URI(uri.scheme.lowercase(), null, uri.host.lowercase(), port, uri.path.trimEnd('/'), null, null).toASCIIString())
        name = mapper.writeValueAsString(listOf(this.scope.server, this.scope.environment, this.scope.account))
    }
    private fun open() { if (retired) throw OfflineCacheException("closed") }
    private fun key(value: OfflineCacheKey, kind: OfflineCacheKind): String {
        if (value.library.isBlank() || value.resource.isBlank() || listOf(value.library, value.resource, value.variant).any { it.length > 2048 }) throw OfflineCacheException("invalid")
        return mapper.writeValueAsString(listOf(value.library, value.resource, value.variant, kind.name))
    }
    private fun allowed(policy: EffectiveClientPolicy, kind: OfflineCacheKind, now: Long) = (account?.admits(policy) ?: true) && policy.environment.value == scope.environment && policy.revision >= 0 && policy.cacheTtlSeconds in 1..300 &&
        policy.expiresAt.toInstant().toEpochMilli() > now && policy.rules.offlineStorageAllowed && (kind !in listOf(OfflineCacheKind.ARTWORK,OfflineCacheKind.GALLERY_ARTWORK) || policy.rules.imagesAllowed) &&
        (kind !in listOf(OfflineCacheKind.GALLERY_METADATA,OfflineCacheKind.GALLERY_ARTWORK) || policy.rules.galleriesAllowed)
    private fun library(entry: OfflineCacheEntry): String? {
        val parts=runCatching {mapper.readValue<List<String>>(entry.key)}.getOrNull() ?: return null
        if(parts.size!=4 || parts.any {it.length>2048} || parts[0].isEmpty() || parts[1].isEmpty() || parts[3]!=entry.kind.name)return null
        return parts[0]
    }
    private fun prune(entries: MutableList<OfflineCacheEntry>, policy: EffectiveClientPolicy, now: Long, library: String) { entries.removeAll { it.retainUntil <= now || this.library(it)==library && !allowed(policy, it.kind, now) } }
    @Synchronized private fun <T> mutate(clearing: Boolean = false, payloads: Map<String, ByteArray> = emptyMap(), isCurrent: ()->Boolean = {true}, retiring: Boolean = false, action: (MutableList<OfflineCacheEntry>) -> T): T {
        repeat(16) {
            if (!clearing) open()
            if(!isCurrent())throw OfflineCacheException("denied")
            val snapshot = storage.read(name)
            if (!clearing) open()
            if(!isCurrent())throw OfflineCacheException("denied")
            val document = (if (clearing) null else snapshot.document) ?: OfflineCacheDocument(1, scope, emptyList())
            if (snapshot.revision < 0 || document.version != 1 || document.scope != scope || document.entries.size > 100_000 || document.entries.any {
                library(it)==null || it.size !in 1..1_073_741_824 || !it.payload.matches(Regex("[0-9a-f-]{36}")) || it.storedAt < 0 || it.freshUntil < it.storedAt || it.retainUntil < it.freshUntil || it.accessedAt < 0
            }) throw OfflineCacheException("corrupt")
            if(document.retired && !clearing)throw OfflineCacheException("closed")
            val entries = document.entries.map { it.copy() }.toMutableList()
            val result = action(entries)
            if (storage.replace(name, snapshot.revision, OfflineCacheDocument(1, scope, entries, retired=retiring), payloads)) {
                if (!clearing) open()
                if(!isCurrent())throw OfflineCacheException("denied")
                return result
            }
        }
        throw OfflineCacheException("contention")
    }
    fun put(key: OfflineCacheKey, kind: OfflineCacheKind, bytes: ByteArray, policy: EffectiveClientPolicy, now: Long, freshForMs: Long, retainForMs: Long, isCurrent: ()->Boolean = {true}) {
        open()
        val id = key(key, kind)
        if (bytes.isEmpty() || bytes.size > maximumBytes) throw OfflineCacheException("capacity")
        if (now < 0 || freshForMs < 0 || retainForMs < freshForMs || retainForMs > 30 * 86_400_000L || now > Long.MAX_VALUE - retainForMs) throw OfflineCacheException("invalid")
        if (!allowed(policy, kind, now)) { mutate { prune(it, policy, now, key.library) }; throw OfflineCacheException("denied") }
        val payload = UUID.randomUUID().toString()
        mutate(payloads = mapOf(payload to bytes.copyOf()), isCurrent=isCurrent) { entries ->
            prune(entries, policy, now, key.library)
            entries.removeAll { it.key == id }
            entries += OfflineCacheEntry(id, kind, payload, bytes.size.toLong(), now, now + minOf(freshForMs, policy.cacheTtlSeconds * 1000), now + retainForMs, now)
            while (entries.size > maximumEntries || entries.sumOf { it.size } > maximumBytes) {
                val victim = entries.filter { it.key != id }.minWithOrNull(compareBy<OfflineCacheEntry> { it.accessedAt }.thenBy { it.key }) ?: throw OfflineCacheException("capacity")
                entries.remove(victim)
            }
        }
    }
    fun get(key: OfflineCacheKey, kind: OfflineCacheKind, policy: EffectiveClientPolicy, now: Long, allowStale: Boolean = false, isCurrent: ()->Boolean = {true}): OfflineCacheRead? {
        open(); if (now < 0) throw OfflineCacheException("invalid")
        val id = key(key, kind)
        val selected = mutate(isCurrent=isCurrent) { entries ->
            prune(entries, policy, now, key.library)
            val entry = entries.firstOrNull { it.key == id } ?: return@mutate null
            val stale = now >= entry.freshUntil || now - entry.storedAt >= policy.cacheTtlSeconds * 1000
            if (stale && !allowStale) return@mutate null
            entry.accessedAt = maxOf(entry.accessedAt, now)
            entry.copy()
        } ?: return null
        val bytes = storage.payload(name, selected.payload)
        open()
        if (bytes == null || bytes.size.toLong() != selected.size) return null
        val live=mutate(isCurrent=isCurrent) {entries->prune(entries,policy,now,key.library);entries.any {it.key==id && it.payload==selected.payload}}
        if(!live)return null
        return OfflineCacheRead(bytes.copyOf(), now >= selected.freshUntil || now - selected.storedAt >= policy.cacheTtlSeconds * 1000, selected.storedAt)
    }
    /** Removes every entry the current policy no longer allows: entries past retention,
     * and entries whose library has no policy, an expired one, or one that disallows
     * offline storage or the entry's kind. [policy] is called with each entry's library. */
    fun purge(policy: (String)->EffectiveClientPolicy?, now: Long) {
        open(); if (now < 0) throw OfflineCacheException("invalid")
        mutate { entries -> entries.removeAll { entry ->
            val library=library(entry);val current=library?.let(policy)
            entry.retainUntil <= now || current == null || !allowed(current, entry.kind, now)
        } }
    }
    /** Drops one entry, for example a list projection a sync acknowledgement made stale. */
    fun remove(key: OfflineCacheKey, kind: OfflineCacheKind) { open();val id=key(key,kind);mutate { entries -> entries.removeAll { it.key == id } } }
    fun usage(): OfflineCacheUsage = mutate { OfflineCacheUsage(it.sumOf { entry -> entry.size }, it.size) }
    fun clear() { mutate { it.clear() } }
    internal fun retire() {retired=true}
    fun close() { retire();mutate(clearing=true,retiring=true) {it.clear()} }
}
