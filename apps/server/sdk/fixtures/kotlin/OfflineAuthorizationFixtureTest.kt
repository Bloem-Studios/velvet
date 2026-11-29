package app.velvet.sdk

import app.velvet.sdk.models.OfflineAuthorizationContext
import com.fasterxml.jackson.module.kotlin.jacksonObjectMapper
import com.fasterxml.jackson.module.kotlin.readValue
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec
import java.util.Base64

class OfflineAuthorizationFixtureTest : StringSpec({
    "Go-issued grant binds exact content account signature expiry and clock" {
        val mapper = jacksonObjectMapper()
        val fixture = mapper.readTree(javaClass.getResourceAsStream("/offline-authorization.json"))
        val token = fixture["token"].asText()
        val trusted = mapper.treeToValue(fixture["trusted"], OfflineAuthorizationContext::class.java)
        val media = mapper.treeToValue(fixture["media"], OfflineMediaIdentity::class.java)
        val grant = OfflineAuthorization.verify(token, trusted, media, 1001)
        grant.exp shouldBe 4600L; grant.iat shouldBe 1000L; grant.policyRevision shouldBe 7L
        grant.permissions shouldBe OfflinePlaybackPermissions(true, false, false)
        val originalToken = token; val originalMedia = media
        data class Case(val token: String = originalToken, val context: OfflineAuthorizationContext = trusted, val media: OfflineMediaIdentity = originalMedia, val now: Long = 1001, val highWater: Long = 0, val error: String)
        for (case in listOf(
            Case(now = 4600, error = "expired"), Case(now = 999, error = "clock"), Case(highWater = 1002, error = "clock"),
            Case(context = trusted.copy(subject = "c".repeat(64)), error = "identity"),
            Case(context = trusted.copy(environment = OfflineAuthorizationContext.Environment.demo), error = "identity"),
            Case(media = media.copy(sha256 = "c".repeat(64)), error = "identity"), Case(media = media.copy(renditionId = "other"), error = "identity"),
            Case(media = media.copy(sizeBytes = 12344), error = "identity"),
            Case(token = token.split('.').take(2).joinToString(".") + "." + Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(64)), error = "signature")
        )) {
            val result = runCatching { OfflineAuthorization.verify(case.token, case.context, case.media, case.now, case.highWater) }.exceptionOrNull()
            (result as? OfflineAuthorizationException)?.code shouldBe case.error
        }
    }

    // Go-issued offline playback grants bind account, installation, media, signature and time.
    "Go-issued playback grant binds installation account content signature expiry and clock" {
        val mapper = jacksonObjectMapper()
        val fixture = mapper.readTree(javaClass.getResourceAsStream("/offline-download.json"))
        val trusted = mapper.treeToValue(fixture["context"], OfflineAuthorizationContext::class.java)
        val media = mapper.treeToValue(fixture["media"], OfflineMediaIdentity::class.java)
        val installation = fixture["installationId"].asText()
        val grants = fixture["offlineGrants"]
        val valid = grants["valid"].asText()
        val grant = OfflineAuthorization.verifyPlaybackGrant(valid, trusted, media, installation, 1001)
        grant.jti shouldBe fixture["offlineGrantIds"]["valid"].asText(); grant.iat shouldBe 1000L; grant.exp shouldBe 4000L
        grant.sub shouldBe trusted.subject; grant.installation shouldBe installation; grant.permissions shouldBe OfflinePlaybackPermissions(false, false, false)
        val parts = valid.split('.')
        val encoder = Base64.getUrlEncoder().withoutPadding()
        // A payload edited to another installation keeps the old signature.
        val claims = mapper.readValue<MutableMap<String, Any?>>(Base64.getUrlDecoder().decode(parts[1]))
        claims["installation"] = "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15"
        val edited = parts[0] + "." + encoder.encodeToString(mapper.writeValueAsBytes(claims)) + "." + parts[2]
        val zeroSignature = parts[0] + "." + parts[1] + "." + encoder.encodeToString(ByteArray(64))
        val grantedMedia = media
        data class Case(val token: String = valid, val context: OfflineAuthorizationContext = trusted, val media: OfflineMediaIdentity = grantedMedia,
            val installation: String = fixture["installationId"].asText(), val now: Long = 1001, val highWater: Long = 0, val error: String)
        for (case in listOf(
            Case(now = 4000, error = "expired"), Case(now = 999, error = "clock"), Case(highWater = 1002, error = "clock"),
            Case(installation = "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15", error = "identity"),
            Case(context = trusted.copy(subject = "c".repeat(64)), error = "identity"),
            Case(media = media.copy(renditionId = "66666666-6666-4666-8666-666666666666"), error = "identity"),
            Case(token = grants["otherInstallation"].asText(), error = "identity"), Case(token = grants["otherAccount"].asText(), error = "identity"),
            Case(token = grants["otherMedia"].asText(), error = "identity"), Case(token = fixture["token"].asText(), error = "invalid"),
            Case(token = zeroSignature, error = "signature"),
            Case(token = edited, installation = "6f1c3a52-9d4e-4b7a-8c21-5e0f9a3b7d15", error = "signature")
        )) {
            val result = runCatching { OfflineAuthorization.verifyPlaybackGrant(case.token, case.context, case.media, case.installation, case.now, case.highWater) }.exceptionOrNull()
            (result as? OfflineAuthorizationException)?.code shouldBe case.error
        }
        // An unsigned token (alg none) and a token naming another key are refused, for both token types.
        fun header(fields: Map<String, String>) = encoder.encodeToString(mapper.writeValueAsBytes(fields))
        val downloadParts = fixture["token"].asText().split('.')
        for ((token, type) in listOf(parts to "velvet-offline-grant+jwt", downloadParts to "velvet-offline+jwt")) {
            val unsigned = header(mapOf("alg" to "none", "typ" to type, "kid" to trusted.serverId)) + "." + token[1] + "."
            val foreignKey = header(mapOf("alg" to "ES256", "typ" to type, "kid" to "c".repeat(64))) + "." + token[1] + "." + token[2]
            for (forged in listOf(unsigned, foreignKey)) {
                (runCatching { OfflineAuthorization.verifyPlaybackGrant(forged, trusted, media, installation, 1001) }.exceptionOrNull() as? OfflineAuthorizationException)?.code shouldBe "invalid"
                (runCatching { OfflineAuthorization.verify(forged, trusted, media, 1001) }.exceptionOrNull() as? OfflineAuthorizationException)?.code shouldBe "invalid"
            }
        }
        // A playback grant is never accepted as a download authorization.
        (runCatching { OfflineAuthorization.verify(valid, trusted, media, 1001) }.exceptionOrNull() as? OfflineAuthorizationException)?.code shouldBe "invalid"
    }
})
