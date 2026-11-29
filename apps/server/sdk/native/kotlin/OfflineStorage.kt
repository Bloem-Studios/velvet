package app.velvet.sdk

import com.fasterxml.jackson.module.kotlin.jacksonObjectMapper
import com.fasterxml.jackson.module.kotlin.readValue
import java.io.File
import java.io.FileOutputStream
import java.nio.channels.FileChannel
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.nio.file.StandardOpenOption
import java.security.MessageDigest

/** Small revisioned documents and separate immutable payloads. Payload publication,
 * document replacement and obsolete-byte removal share the same transaction. */
data class OfflineRecord(val revision: Long, val data: ByteArray?)
interface OfflineDocumentStorage {
    fun read(scope: String, collection: String): OfflineRecord
    fun replace(scope: String, collection: String, revision: Long, data: ByteArray, payloads: Map<String, ByteArray>, livePayloads: Set<String>): Boolean
    fun payload(scope: String, collection: String, id: String, maximumBytes: Long = 1_073_741_824): ByteArray?
    /** Identifies the stored data, so one download manager owns it per scope in a process. Null
     * (the default) makes each storage object its own namespace; file storage uses its directory's real path. */
    val offlineNamespace: String? get() = null
}
class OfflineStorageException(val code: String) : IllegalStateException("Offline storage: $code")

/** The root belongs inside the application's private, OS-protected data directory. */
class FileOfflineStorage(private val root: File, private val maximumDocumentBytes: Long = 16L * 1024 * 1024) : OfflineDocumentStorage {
    /** The directory's real path: symlinks and case spellings on a case-insensitive volume fold
     * to one namespace. The directory is created first, as the first storage call would. */
    override val offlineNamespace: String get() {
        runCatching {root.mkdirs()}
        return "file:" + runCatching {root.toPath().toRealPath().toString()}.getOrElse {root.canonicalPath}
    }
    private data class Record(val revision: Long, val data: ByteArray?, val livePayloads: Set<String> = emptySet())
    private val mapper = jacksonObjectMapper()
    private fun name(scope: String, collection: String): String {
        if (scope.toByteArray().size > 8192 || !collection.matches(Regex("[a-z][a-z0-9-]{0,31}"))) throw OfflineStorageException("invalid")
        return MessageDigest.getInstance("SHA-256").digest(mapper.writeValueAsBytes(listOf(scope,collection))).joinToString("") { "%02x".format(it) }
    }
    private fun <T> locked(scope: String, collection: String, action: (File) -> T): T {
        val key = name(scope, collection)
        return synchronized(locks.computeIfAbsent(root.canonicalPath + "/" + key) { Any() }) {
            if (!root.exists() && !root.mkdirs()) throw OfflineStorageException("denied")
            FileChannel.open(File(root,key+".lock").toPath(),StandardOpenOption.CREATE,StandardOpenOption.WRITE).use { channel ->
                channel.lock().use { action(File(root,key+".json")) }
            }
        }
    }
    private fun load(file: File): Record {
        if (!file.exists()) return Record(0,null)
        if (file.length() > maximumDocumentBytes*2+8*1024*1024) throw OfflineStorageException("capacity")
        val record = try { mapper.readValue<Record>(file) } catch (_: Exception) { throw OfflineStorageException("corrupt") }
        if (record.revision < 0 || (record.data?.size?.toLong() ?: 0) > maximumDocumentBytes || record.livePayloads.size > 100_000) throw OfflineStorageException("corrupt")
        return record
    }
    private fun atomic(file: File, data: ByteArray) {
        val temporary = File.createTempFile("offline", ".tmp",file.parentFile)
        try {
            temporary.setReadable(false,false);temporary.setWritable(false,false)
            if (!temporary.setReadable(true,true) || !temporary.setWritable(true,true)) throw OfflineStorageException("denied")
            FileOutputStream(temporary).use { it.write(data);it.fd.sync() }
            Files.move(temporary.toPath(),file.toPath(),StandardCopyOption.ATOMIC_MOVE,StandardCopyOption.REPLACE_EXISTING)
        } finally {temporary.delete()}
    }
    override fun read(scope: String, collection: String): OfflineRecord = locked(scope,collection) { file ->
        val record=load(file);OfflineRecord(record.revision,record.data?.copyOf())
    }
    override fun replace(scope: String, collection: String, revision: Long, data: ByteArray, payloads: Map<String,ByteArray>, livePayloads: Set<String>): Boolean = locked(scope,collection) { file ->
        val old=load(file)
        if (old.revision!=revision) return@locked false
        if (revision==Long.MAX_VALUE || data.size > maximumDocumentBytes || livePayloads.size>100_000 ||
            (livePayloads + payloads.keys).any { !it.matches(Regex("[0-9a-f-]{36}")) } ||
            livePayloads.any { it !in old.livePayloads && it !in payloads } || payloads.keys.any { it in old.livePayloads }) throw OfflineStorageException("invalid")
        val directory=File(root,file.nameWithoutExtension+".payloads")
        if (!directory.exists() && !directory.mkdirs()) throw OfflineStorageException("denied")
        for ((id,bytes) in payloads) if (id in livePayloads) {
            if (bytes.size > 1_073_741_824) throw OfflineStorageException("capacity")
            atomic(File(directory,id),bytes)
        }
        atomic(file,mapper.writeValueAsBytes(Record(revision+1,data,livePayloads)))
        directory.listFiles()?.filter { it.name !in livePayloads }?.forEach { it.delete() }
        true
    }
    override fun payload(scope: String, collection: String, id: String, maximumBytes: Long): ByteArray? = locked(scope,collection) { file ->
        if (!id.matches(Regex("[0-9a-f-]{36}")) || maximumBytes < 0) throw OfflineStorageException("invalid")
        val blob=File(File(root,file.nameWithoutExtension+".payloads"),id)
        if (!blob.exists()) null else { if (blob.length()>maximumBytes) throw OfflineStorageException("capacity");blob.readBytes() }
    }
    private companion object { val locks=java.util.concurrent.ConcurrentHashMap<String,Any>() }
}
