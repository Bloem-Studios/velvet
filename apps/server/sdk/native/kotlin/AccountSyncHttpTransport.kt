package app.velvet.sdk

import app.velvet.sdk.apis.DefaultApi
import app.velvet.sdk.infrastructure.ApiClient
import app.velvet.sdk.infrastructure.RequestConfig
import app.velvet.sdk.infrastructure.Serializer
import app.velvet.sdk.models.AccountSyncMutation
import app.velvet.sdk.models.AccountSyncRead
import app.velvet.sdk.models.AccountSyncResult
import app.velvet.sdk.models.AccountSyncTarget
import com.fasterxml.jackson.core.JsonProcessingException
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Request
import okhttp3.Response
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.MediaType.Companion.toMediaType
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.URI
import java.security.MessageDigest
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter
import java.util.concurrent.CancellationException
import java.util.concurrent.CompletableFuture
import java.util.concurrent.ExecutionException

/** Generated paths/DTOs and the account's existing HTTP/token owner. Error
 * headers are authoritative before any optional/truncated body is consumed, except
 * a 409: its bounded body tells `accountMismatch` and `cleared` (user_data_erased, with the
 * refused category and the account's generations) from any other conflict (`invalid`).
 * An OkHttp client gets a network interceptor that checks each mutation's
 * [AccountSyncSendGate] (from the request tag) before the request goes on the wire. */
class AccountSyncHttpTransport(scope: OfflineScope, private val api: DefaultApi,
    client: Call.Factory = ApiClient.defaultClient,
    /** Sees each answer's status and headers before any of its body is read. False refuses the answer
     * as `accountMismatch` (an app names an answer made for another account than the one it signed in
     * as; Core's `Velvet-Account`), and none of its body is read. */
    private val answerCheck: (Response) -> Boolean = { true }) {
    /** An OkHttp client gets the gate interceptor and never resends silently: no redirects, and no retry
     * on connection failure (a resend after a failure would be an exchange the outbox can't account for). */
    private val client: Call.Factory = if (client is okhttp3.OkHttpClient)
        client.newBuilder().followRedirects(false).followSslRedirects(false).retryOnConnectionFailure(false)
            .addNetworkInterceptor(AccountSyncSendGateInterceptor).build() else client
    private val interceptsGate = client is okhttp3.OkHttpClient
    private val server: String
    init {
        val uri = runCatching { URI(scope.server) }.getOrNull()
        require(uri != null && uri.scheme in listOf("http", "https") && !uri.host.isNullOrBlank() && uri.userInfo == null && uri.query == null && uri.fragment == null)
        server = scope.server.trimEnd('/')
    }
    /** [expectedAccount] (see [Companion.expectedAccount]) names the account the read is made
     * for. Core refuses a read for another account than the token's with 409, thrown as
     * `accountMismatch`. Null sends none, as before. */
    fun read(target: AccountSyncTarget, cancellation: AccountSyncCancellation, expectedAccount: String? = null): AccountSyncResult {
        if (expectedAccount != null && !expectedAccountPattern.matches(expectedAccount)) throw AccountSyncTransportException("invalid")
        return send(api.readAccountSyncResourceRequestConfig(AccountSyncRead(target, expectedAccount), DefaultApi.VelvetAPIVersionReadAccountSyncResource.v1), cancellation)
    }

    /** [expectedAccount] is sent as the mutation's `expectedAccount` (the outbox builds its
     * mutations without one). A mutation that already names another account is invalid.
     * `input.clearGeneration` is the generation of the target's category (the outbox sets it).
     * [gate] (by default the one the outbox put on [cancellation]) tags the call. For an OkHttp client a
     * network interceptor checks it before every exchange of the call, after authorization (a follow-up
     * that lost the tag is refused); for another client it is checked immediately before
     * `call.enqueue`. A refusal before anything was sent throws `withheld`; after an exchange passed
     * the gate it throws `network` (an uncertain send). */
    fun apply(input: AccountSyncMutation, cancellation: AccountSyncCancellation, expectedAccount: String? = null,
        gate: AccountSyncSendGate? = cancellation.sendGate): AccountSyncResult {
        val bound = when {
            expectedAccount == null -> input
            !expectedAccountPattern.matches(expectedAccount) || input.expectedAccount != null && input.expectedAccount != expectedAccount ->
                throw AccountSyncTransportException("invalid")
            else -> input.copy(expectedAccount = expectedAccount)
        }
        return send(api.applyAccountSyncMutationRequestConfig(bound, DefaultApi.VelvetAPIVersionApplyAccountSyncMutation.v1), cancellation, gate)
    }

    companion object {
        private val expectedAccountPattern = Regex("[a-f0-9]{64}")

        /** The `expectedAccount` of an OIDC user's account, as Core names it: the lowercase hex
         * SHA-256 of "oidc" NUL issuer NUL subject, taken exactly as they are (no trimming). A
         * user device names its owner's account. It is not `EffectiveClientPolicy.accountId`.
         * Pass the claims as decoded; an unpaired surrogate counts as U+FFFD, as Core (Go) reads
         * it. As in Core, an empty issuer or a subject of only white space (Go's
         * `strings.TrimSpace`) names no account (null): send nothing for it. */
        fun expectedAccount(issuer: String, subject: String): String? {
            val iss = wellFormed(issuer); val sub = wellFormed(subject)
            if (iss.isEmpty() || sub.codePoints().allMatch(::goSpace)) return null
            return MessageDigest.getInstance("SHA-256").digest("oidc\u0000$iss\u0000$sub".toByteArray(Charsets.UTF_8))
                .joinToString("") { "%02x".format(it) }
        }
        /** Go's `unicode.IsSpace`, which `strings.TrimSpace` trims. */
        private fun goSpace(c: Int): Boolean = c in 0x09..0x0D || c == 0x20 || c == 0x85 || c == 0xA0 || c == 0x1680 ||
            c in 0x2000..0x200A || c == 0x2028 || c == 0x2029 || c == 0x202F || c == 0x205F || c == 0x3000
        /** Each unpaired surrogate becomes U+FFFD (`toByteArray` would write '?'). */
        private fun wellFormed(value: String): String = buildString(value.length) {
            var index = 0
            while (index < value.length) {
                val c = value[index]
                if (c.isHighSurrogate() && index + 1 < value.length && value[index + 1].isLowSurrogate()) { append(c).append(value[index + 1]); index += 2; continue }
                append(if (c.isSurrogate()) '�' else c); index++
            }
        }
    }

    /** The call runs on the client's dispatcher and this thread only waits. Cancelling
     * [cancellation] or interrupting this thread (a stopped worker, `runInterruptible`)
     * cancels the OkHttp call, whether it is waiting for headers or reading the body,
     * and throws [CancellationException]. */
    private fun <T> send(config: RequestConfig<T>, cancellation: AccountSyncCancellation, gate: AccountSyncSendGate? = null): AccountSyncResult {
        if (cancellation.isCancelled || Thread.currentThread().isInterrupted) throw CancellationException()
        val body = Serializer.jacksonObjectMapper.writeValueAsBytes(config.body)
        if (body.size > 512 * 1024) throw AccountSyncTransportException("invalid")
        val builder = Request.Builder().url(server + config.path).post(body.toRequestBody("application/json".toMediaType()))
        config.headers.forEach { (name, value) -> builder.header(name, value) }
        api.accessTokenProvider()?.takeIf { it.isNotBlank() }?.let { builder.header("Authorization", "Bearer $it") }
        if (gate != null) builder.tag(AccountSyncSendGate::class.java, gate)
        // An early refusal, after the token; the decisive check is below (another client) or in the interceptor.
        if (gate != null && !gate.admits()) throw refusal(gate)
        val call = client.newCall(builder.build())
        val outcome = CompletableFuture<ByteArray>()
        val registration = cancellation.onCancel { call.cancel(); outcome.completeExceptionally(CancellationException()) }
        try {
            // Another client than OkHttp gets its check here, immediately before the call is enqueued.
            if (gate != null && !interceptsGate && !gate.admitsSend()) throw refusal(gate)
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) { outcome.completeExceptionally(e) }
                override fun onResponse(call: Call, response: Response) {
                    try { response.use { outcome.complete(read(it, call)) } } catch (error: Throwable) { outcome.completeExceptionally(error) }
                }
            })
            val bytes = try { outcome.get() } catch (_: InterruptedException) {
                call.cancel(); Thread.currentThread().interrupt(); throw CancellationException()
            } catch (error: ExecutionException) {
                if (cancellation.isCancelled || call.isCanceled()) throw CancellationException()
                if (error.cause is AccountSyncWithheldException && gate != null) throw refusal(gate)
                throw error.cause ?: error
            }
            return try { Serializer.jacksonObjectMapper.readValue(bytes, AccountSyncResult::class.java) }
            catch (_: Exception) { throw AccountSyncTransportException("invalid") }
        } finally { registration.close() }
    }
    /** `withheld` while nothing was sent; once an exchange passed the gate, an uncertain send. */
    private fun refusal(gate: AccountSyncSendGate) = AccountSyncTransportException(if (gate.sent) "network" else "withheld")
    // Runs on the dispatcher thread. Denial status is delivered before any body read.
    private fun read(response: Response, call: Call): ByteArray {
        if (!answerCheck(response)) throw AccountSyncTransportException("accountMismatch")
        if (!response.isSuccessful) {
            if (response.code == 409) throw conflict(response, call)
            val code = when (response.code) { 401 -> "authentication"; 403 -> "permission"; 426 -> "upgrade"; 429 -> "server"; in 500..599 -> "server"; else -> "invalid" }
            throw AccountSyncTransportException(code, retryDelay(response.header("Retry-After")))
        }
        return body(response, call, 1024 * 1024)
    }
    // A 409 names its cause in its bounded error body: account_mismatch is Core's expectedAccount
    // guard (nothing was read or written); user_data_erased refused a write made against another
    // clear generation and names its category and the account's generations (malformed details are
    // invalid); any other 409 is invalid. A body that fails to arrive is a network failure, so the
    // operation is sent again rather than marked invalid.
    private fun conflict(response: Response, call: Call): AccountSyncTransportException {
        val error = try { Serializer.jacksonObjectMapper.readTree(body(response, call, 64 * 1024))?.get("error") }
            catch (error: IOException) { if (error is JsonProcessingException) null else throw error }
        val code = error?.get("code")?.takeIf { it.isTextual }?.asText()
        return when (code) {
            "account_mismatch" -> AccountSyncTransportException("accountMismatch")
            "user_data_erased" -> erased(error.get("details")) ?: AccountSyncTransportException("invalid")
            else -> AccountSyncTransportException("invalid")
        }
    }
    private fun erased(details: com.fasterxml.jackson.databind.JsonNode?): AccountSyncTransportException? {
        val category = details?.get("category")?.takeIf { it.isTextual }?.let { AccountSyncCategory.fromKey(it.asText()) } ?: return null
        val map = details.get("clearGenerations")?.takeIf { it.isObject } ?: return null
        val values = mutableMapOf<String, Long>()
        for ((key, value) in map.properties()) {
            if (!value.isIntegralNumber || !value.canConvertToLong()) return null
            values[key] = value.asLong()
        }
        val generations = AccountSyncClearGenerations.categories(values) ?: return null
        return AccountSyncTransportException("cleared", cleared = AccountSyncCleared(category, generations))
    }
    private fun body(response: Response, call: Call, limit: Int): ByteArray {
        val input = response.body?.byteStream() ?: throw AccountSyncTransportException("invalid")
        val output = ByteArrayOutputStream()
        val buffer = ByteArray(8192)
        while (true) {
            if (call.isCanceled()) throw CancellationException()
            val count = input.read(buffer); if (count < 0) break
            if (output.size() + count > limit) throw AccountSyncTransportException("invalid")
            output.write(buffer, 0, count)
        }
        return output.toByteArray()
    }
    private fun retryDelay(value: String?): Long {
        if (value == null) return 0
        value.toLongOrNull()?.let { return it.coerceIn(0, 86400) * 1000 }
        return runCatching { (ZonedDateTime.parse(value, DateTimeFormatter.RFC_1123_DATE_TIME).toInstant().toEpochMilli() - System.currentTimeMillis()).coerceIn(0, 86400000) }.getOrDefault(0)
    }
}
