package app.velvet.sdk

import app.velvet.sdk.apis.DefaultApi
import app.velvet.sdk.models.AccountSyncTarget
import app.velvet.sdk.models.CanonicalScene
import app.velvet.sdk.models.ClientPolicyRules
import app.velvet.sdk.models.EffectiveClientPolicy
import app.velvet.sdk.models.OfflineAuthorizationContext
import com.fasterxml.jackson.module.kotlin.jacksonObjectMapper
import com.fasterxml.jackson.module.kotlin.readValue
import com.sun.net.httpserver.HttpServer
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec
import okhttp3.OkHttpClient
import java.net.InetSocketAddress
import java.nio.file.Files
import java.time.OffsetDateTime
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference

class OfflineDownloadsFixtureTest : StringSpec({
    "file-backed downloads resume real generated HTTP ranges and retain bounded offline authority" {
        val mapper=jacksonObjectMapper().findAndRegisterModules()
        val fixture=mapper.readTree(javaClass.getResourceAsStream("/offline-download.json"))
        val context=mapper.treeToValue(fixture["context"],OfflineAuthorizationContext::class.java)
        val media=mapper.treeToValue(fixture["media"],OfflineMediaIdentity::class.java)
        val source=mapper.readTree(javaClass.getResourceAsStream("/canonical-scene.json"))
        (source as com.fasterxml.jackson.databind.node.ObjectNode).put("id",media.sceneId)
        (source["library"] as com.fasterxml.jackson.databind.node.ObjectNode).put("id",media.libraryId)
        val edition=source["editions"][0] as com.fasterxml.jackson.databind.node.ObjectNode;edition.put("id",media.editionId)
        val presentation=edition["presentations"][0] as com.fasterxml.jackson.databind.node.ObjectNode;presentation.put("id",media.presentationId)
        val rendition=presentation["renditions"][0] as com.fasterxml.jackson.databind.node.ObjectNode;rendition.put("id",media.renditionId)
        (rendition["blob"] as com.fasterxml.jackson.databind.node.ObjectNode).put("sha256",media.sha256).put("sizeBytes",media.sizeBytes)
        val selectedScene=mapper.treeToValue(source,CanonicalScene::class.java)
        val token=fixture["token"].asText();val bytes=ByteArray(fixture["recipe"]["sizeBytes"].asInt()) {(it%251).toByte()}
        val template: EffectiveClientPolicy=mapper.readValue(javaClass.getResourceAsStream("/offline-cache-policy.json"))
        val allowed=template.copy(expiresAt=OffsetDateTime.parse("1970-01-01T00:30:00Z"),accountId=context.subject,rules=template.rules.copy(downloadsAllowed=true,originalMediaAllowed=true,
            maxDownloadBytes=bytes.size*3L,allowedRenditionClasses=setOf(ClientPolicyRules.AllowedRenditionClasses.original,ClientPolicyRules.AllowedRenditionClasses.offline)))
        val policy=AtomicReference(allowed);val now=AtomicLong(1000000);val firstFailure=AtomicBoolean(true)
        val mode=AtomicReference("resume");val offsets=java.util.Collections.synchronizedList(mutableListOf<Long>())
        val server=HttpServer.create(InetSocketAddress("127.0.0.1",0),0)
        server.createContext("/") {exchange->
            val range=Regex("bytes=(\\d+)-(\\d+)").matchEntire(exchange.requestHeaders.getFirst("Range")) ?: error("Missing Range")
            val start=range.groupValues[1].toInt();val end=range.groupValues[2].toInt();offsets+=start.toLong()
            if(mode.get()=="resume" && start>0 && firstFailure.getAndSet(false)) {exchange.sendResponseHeaders(503,-1);exchange.close()}
            else if(mode.get()=="ignore") {exchange.sendResponseHeaders(200,bytes.size.toLong());exchange.responseBody.use {it.write(bytes)}}
            else {
                val part=bytes.copyOfRange(start,end+1);if(mode.get()=="corrupt")part[0]=(part[0].toInt() xor 1).toByte()
                exchange.responseHeaders.add("Content-Range","bytes $start-$end/${bytes.size}");exchange.responseHeaders.add("ETag","\"${media.sha256}\"")
                exchange.sendResponseHeaders(206,part.size.toLong());exchange.responseBody.use {it.write(part)}
            }
        }
        server.start()
        val root=Files.createTempDirectory("velvet-downloads").toFile()
        val executor=Executors.newSingleThreadExecutor()
        val client=OkHttpClient.Builder().readTimeout(3,TimeUnit.SECONDS).build()
        val scope=OfflineScope("http://127.0.0.1:${server.address.port}","production","session-a")
        val storage=FileOfflineStorage(root)
        val authority: OfflineDownloadAuthority={policy.get()}
        val installation=fixture["installationId"].asText();val validGrant=fixture["offlineGrants"]["valid"].asText()
        var account=OfflineAccountSession(scope,storage,{now.get()},downloadBytes=bytes.size*3L,installationId=installation)
        val blocked=AtomicBoolean(false);val storageEntered=CountDownLatch(1);val releaseStorage=CountDownLatch(1)
        val gated=object: OfflineDocumentStorage by FileOfflineStorage(root) {
            override fun read(scope: String, collection: String): OfflineRecord {
                if(blocked.getAndSet(false)){storageEntered.countDown();check(releaseStorage.await(3,TimeUnit.SECONDS))};return FileOfflineStorage(root).read(scope,collection)
            }
        }
        var manager=account.downloads
        try {
            val api=DefaultApi(scope.server,client);api.accessTokenProvider={"synthetic-fixture"}
            val transport=OfflineDownloadHttpTransport(scope,api,client)
            manager.pinContext(context,authority)
            val invalid=selectedScene.copy(library=selectedScene.library.copy(id=java.util.UUID.randomUUID()))
            (runCatching {manager.add(media,token,authority,invalid)}.exceptionOrNull() as? OfflineDownloadException)?.code shouldBe "identity"
            val id=manager.add(media,token,authority,selectedScene)
            manager.run(id,transport,authority)
            manager.list(authority).single().state shouldBe OfflineDownloadState.FAILED
            manager.list(authority).single().downloadedBytes shouldBe 4L*1024*1024
            account.retire() // A restart: the earlier owner is gone before the next opens.
            account=OfflineAccountSession(scope,gated,{now.get()},downloadBytes=bytes.size*3L,installationId=installation)
            manager=account.downloads
            manager.retry(id,authority);manager.run(id,transport,authority)
            manager.list(authority).single().state shouldBe OfflineDownloadState.COMPLETE
            manager.list(authority).single().scene?.title shouldBe "Canonical Fixture Scene"
            manager.list(authority).single().scene?.editions?.size shouldBe 1
            manager.list(authority).single().scene?.editions?.single()?.presentations?.single()?.stereoLayout shouldBe "side_by_side"
            offsets.toList() shouldBe listOf(0L,4L*1024*1024,4L*1024*1024)
            now.set(1800001)
            // Without a playback grant there is no local playback.
            (runCatching {manager.open(id,OfflinePlaybackMode.THEATER,{},authority)}.exceptionOrNull() as? OfflineDownloadException)?.code shouldBe "authorization"
            policy.set(allowed.copy(expiresAt=OffsetDateTime.parse("1970-01-01T01:00:00Z")))
            manager.add(media,token,authority,selectedScene) // The stale reconcile dropped the snapshot; the app passes it again.
            manager.attachPlaybackGrant(id,validGrant)
            val stopped=CountDownLatch(1)
            val local=manager.open(id,OfflinePlaybackMode.THEATER,{stopped.countDown()},authority)
            local.scene?.editions?.single()?.presentations?.single()?.projection shouldBe "equirectangular_180"
            local.read(4L*1024*1024-5,20).toList() shouldBe bytes.copyOfRange(4*1024*1024-5,4*1024*1024+15).toList()
            offsets.size shouldBe 3
            policy.set(allowed.copy(expiresAt=OffsetDateTime.parse("1970-01-01T01:00:00Z"),rules=allowed.rules.copy(downloadsAllowed=false)))
            // The reader stops before the protected-storage cleanup can proceed.
            policy.set(allowed.copy(expiresAt=OffsetDateTime.parse("1970-01-01T01:00:00Z")))
            policy.set(policy.get().copy(rules=policy.get().rules.copy(offlineStorageAllowed=false)))
            blocked.set(true)
            val teardown=executor.submit {manager.reconcile(authority)}
            stopped.await(2,TimeUnit.SECONDS) shouldBe true
            storageEntered.await(2,TimeUnit.SECONDS) shouldBe true
            releaseStorage.countDown();teardown.get(3,TimeUnit.SECONDS)
            // Offline storage disallowed: the job and its catalog snapshot are gone.
            manager.list() shouldBe emptyList()
            (runCatching {local.read(0,1)}.exceptionOrNull() as? OfflineDownloadException)?.code shouldBe "unavailable"
            manager.cancel(id)
            policy.set(allowed.copy(expiresAt=OffsetDateTime.parse("1970-01-01T01:00:00Z")))
            mode.set("ignore");val ignored=manager.add(media,token,authority);manager.run(ignored,transport,authority)
            manager.list().single().failure shouldBe "range";manager.cancel(ignored)
            mode.set("corrupt");val corrupt=manager.add(media,token,authority);manager.run(corrupt,transport,authority)
            manager.list().single().failure shouldBe "integrity";manager.list().single().downloadedBytes shouldBe 0L;manager.cancel(corrupt)
            // An answer the app refuses (made for another account) fails as accountMismatch with no bytes kept.
            mode.set("resume");val refusing=OfflineDownloadHttpTransport(scope,api,client) {false}
            val foreign=manager.add(media,token,authority);manager.run(foreign,refusing,authority)
            manager.list().single().failure shouldBe "accountMismatch";manager.list().single().downloadedBytes shouldBe 0L;manager.cancel(foreign)
            mode.set("resume");val good=manager.add(media,token,authority);manager.run(good,transport,authority)
            now.set(1800000)
            (runCatching {manager.open(good,OfflinePlaybackMode.THEATER,{},authority)}.exceptionOrNull() as? OfflineDownloadException)?.code shouldBe "clock"
            now.set(4600000);manager.reconcile(authority)
            manager.list().single().state shouldBe OfflineDownloadState.EXPIRED
            manager.list().single().downloadedBytes shouldBe 0L
            account.close()
            (runCatching {OfflineDownloadManager(scope,storage,{now.get()}).list()}.exceptionOrNull() as? OfflineDownloadException)?.code shouldBe "closed"
        } finally {runCatching {account.close()};executor.shutdownNow();client.dispatcher.executorService.shutdownNow();client.connectionPool.evictAll();server.stop(0);root.deleteRecursively()}
    }

    // A completed download plays only under a valid offline playback grant for this
    // installation and account. A fresh policy is not enough, and a missing or stale
    // policy no longer stops a granted download; the grant's own expiry does.
    "a completed download plays only under a valid playback grant" {
        val f=loadDownloadFixture(javaClass)
        val policy=AtomicReference<EffectiveClientPolicy?>(f.allowed);val now=AtomicLong(1000000);val stops=java.util.concurrent.atomic.AtomicInteger()
        val authority: OfflineDownloadAuthority={policy.get()}
        val root=Files.createTempDirectory("velvet-downloads-grant").toFile()
        val account=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production","fail-closed"),FileOfflineStorage(root),{now.get()},downloadBytes=f.bytes.size*3L,installationId=f.installation)
        val manager=account.downloads
        fun payloadFiles()=root.walkTopDown().filter {it.isFile && it.parentFile.name.endsWith(".payloads")}.count()
        val name=f.mapper.writeValueAsString(listOf("https://offline.download.invalid","production","fail-closed"))
        fun stored()=String(requireNotNull(FileOfflineStorage(root).read(name,"downloads").data))
        fun code(block: ()->Any?)=(runCatching(block).exceptionOrNull() as? OfflineDownloadException)?.code
        fun authCode(block: ()->Any?)=(runCatching(block).exceptionOrNull() as? OfflineAuthorizationException)?.code
        try {
            manager.pinContext(f.context,authority)
            account.account.accountId shouldBe f.context.subject // The pinned context binds the session's account.
            manager.installationId() shouldBe f.installation
            val id=manager.add(f.media,f.token,authority,f.scene);manager.run(id,f.transport,authority)
            manager.list(authority).single().state shouldBe OfflineDownloadState.COMPLETE
            manager.list(authority).single().scene?.title shouldBe "Canonical Fixture Scene"
            manager.list(authority).single().playbackGrantExpiresAt shouldBe null

            // A fresh policy alone admits no bytes.
            code {manager.open(id,OfflinePlaybackMode.THEATER,{},authority)} shouldBe "authorization"
            // Grants for another installation, account or media, the download authorization in
            // place of a grant, and a tampered grant are all refused and nothing is kept.
            val valid=f.grants.getValue("valid");val parts=valid.split('.')
            val payload=parts[1].toCharArray();payload[10]=if(payload[10]=='A') 'B' else 'A'
            for((token,expected) in listOf(f.grants.getValue("otherInstallation") to "identity",f.grants.getValue("otherAccount") to "identity",
                f.grants.getValue("otherMedia") to "identity",f.token to "invalid",parts[0]+"."+String(payload)+"."+parts[2] to "signature")) {
                authCode {manager.attachPlaybackGrant(id,token)} shouldBe expected
            }
            manager.list(authority).single().playbackGrantExpiresAt shouldBe null
            manager.attachPlaybackGrant(id,valid)
            manager.list().single().playbackGrantExpiresAt shouldBe 4000000L
            val local=manager.open(id,OfflinePlaybackMode.THEATER,{stops.incrementAndGet()},authority)
            local.read(0,16).toList() shouldBe f.bytes.copyOfRange(0,16).toList()
            // The grant carries no XR permission.
            (code {manager.open(id,OfflinePlaybackMode.IMMERSIVE,{},authority)}!=null) shouldBe true

            // No policy: the grant alone keeps playing, and the catalog snapshot stays with it.
            policy.set(null)
            account.enforcePolicy(null,now.get())
            stored().contains("Canonical Fixture Scene") shouldBe true // A granted download keeps its catalog snapshot.
            f.mapper.readTree(stored())["jobs"][0]["chunks"].size() shouldBe 2
            local.read(4L*1024*1024-5,20).toList() shouldBe f.bytes.copyOfRange(4*1024*1024-5,4*1024*1024+15).toList()
            // The five-minute rule is gone: a stale policy is no obstacle either.
            policy.set(f.allowed);now.set(1800001)
            local.read(0,4).toList() shouldBe f.bytes.copyOfRange(0,4).toList()
            manager.list(authority).single().scene?.title shouldBe "Canonical Fixture Scene"
            stops.get() shouldBe 0

            // The grant's expiry stops the player; the bytes stay for a new grant.
            now.set(4000000)
            code {local.read(0,1)} shouldBe "authorization"
            stops.get() shouldBe 1
            code {manager.open(id,OfflinePlaybackMode.THEATER,{},authority)} shouldBe "authorization"
            stored().contains("Canonical Fixture Scene") shouldBe false // The catalog snapshot outlived both policy and grant.
            stored().contains(valid) shouldBe false
            manager.list().single().state shouldBe OfflineDownloadState.COMPLETE
            manager.list().single().downloadedBytes shouldBe f.media.sizeBytes

            // Online again: a fresh policy, the scene passed again, and a newer grant.
            val renewedPolicy=f.allowed.copy(expiresAt=OffsetDateTime.parse("1970-01-01T01:15:00Z"));policy.set(renewedPolicy)
            manager.add(f.media,f.token,authority,f.scene)
            val renewed=f.grants.getValue("renewed")
            manager.attachPlaybackGrant(id,renewed)
            // The server no longer knows a grant: it is dropped and a new one is asked for.
            val issued=mutableListOf<Pair<OfflineMediaIdentity,String>>()
            manager.refreshPlaybackGrants({installation,ids->
                installation shouldBe f.installation;ids shouldBe listOf(f.grantIds.getValue("renewed"))
                mapOf(f.grantIds.getValue("renewed") to OfflinePlaybackGrantState.UNKNOWN)
            },{media,installation->issued+=media to installation;renewed},authority)
            issued shouldBe listOf(f.media to f.installation)
            val reopened=manager.open(id,OfflinePlaybackMode.THEATER,{stops.incrementAndGet()},authority)
            reopened.read(4L*1024*1024-5,20).toList() shouldBe f.bytes.copyOfRange(4*1024*1024-5,4*1024*1024+15).toList()

            // A fresh policy that disallows offline downloads still deletes them.
            val disallowed=renewedPolicy.copy(rules=renewedPolicy.rules.copy(downloadsAllowed=false));policy.set(disallowed)
            account.enforcePolicy(disallowed,now.get())
            stops.get() shouldBe 2
            manager.list(authority).single().state shouldBe OfflineDownloadState.DENIED
            manager.list(authority).single().downloadedBytes shouldBe 0L
            manager.list(authority).single().playbackGrantExpiresAt shouldBe null
            payloadFiles() shouldBe 0
            code {reopened.read(0,1)} shouldBe "unavailable"
            manager.list(authority).single().scene?.title shouldBe "Canonical Fixture Scene" // A download denial keeps the row.

            // A policy that disallows offline storage removes everything, grants included.
            val noStorage=renewedPolicy.copy(rules=renewedPolicy.rules.copy(offlineStorageAllowed=false));policy.set(noStorage)
            account.enforcePolicy(noStorage,now.get())
            manager.list(authority) shouldBe emptyList()
            val denied=f.mapper.readTree(stored())
            (denied["context"]==null || denied["context"].isNull) shouldBe true
            denied["jobs"].size() shouldBe 0
            for(leftover in listOf("Canonical Fixture Scene",f.context.serverId,f.context.subject,f.context.publicKey,f.media.renditionId,renewed)) stored().contains(leftover) shouldBe false
        } finally {runCatching {account.close()};root.deleteRecursively()}
    }

    // A revoked grant deletes the download when the device is next online; a failed
    // status call changes nothing.
    "a revoked playback grant deletes the download" {
        val f=loadDownloadFixture(javaClass)
        val now=AtomicLong(1000000);val stops=java.util.concurrent.atomic.AtomicInteger()
        val authority: OfflineDownloadAuthority={f.allowed}
        val root=Files.createTempDirectory("velvet-downloads-revoked").toFile()
        val account=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production","revocation"),FileOfflineStorage(root),{now.get()},downloadBytes=f.bytes.size*3L,installationId=f.installation)
        val manager=account.downloads
        val name=f.mapper.writeValueAsString(listOf("https://offline.download.invalid","production","revocation"))
        fun stored()=String(requireNotNull(FileOfflineStorage(root).read(name,"downloads").data))
        try {
            manager.pinContext(f.context,authority)
            val id=manager.add(f.media,f.token,authority,f.scene);manager.run(id,f.transport,authority)
            manager.attachPlaybackGrant(id,f.grants.getValue("valid"))
            val local=manager.open(id,OfflinePlaybackMode.THEATER,{stops.incrementAndGet()},authority)
            val issued=java.util.concurrent.atomic.AtomicInteger()
            val failed=runCatching {manager.refreshPlaybackGrants({_,_->throw java.io.IOException("offline")},{_,_->issued.incrementAndGet();""},authority)}.exceptionOrNull()
            (failed is java.io.IOException) shouldBe true
            local.read(0,8).toList() shouldBe f.bytes.copyOfRange(0,8).toList()
            issued.get() shouldBe 0
            manager.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.REVOKED}},{_,_->issued.incrementAndGet();""},authority)
            issued.get() shouldBe 0 // A revoked download asks for no new grant.
            stops.get() shouldBe 1
            val row=manager.list().single()
            row.state shouldBe OfflineDownloadState.DENIED;row.failure shouldBe "authorization";row.downloadedBytes shouldBe 0L
            root.walkTopDown().filter {it.isFile && it.parentFile.name.endsWith(".payloads")}.count() shouldBe 0
            ((runCatching {local.read(0,1)}.exceptionOrNull() as? OfflineDownloadException)?.code) shouldBe "unavailable"
            stored().contains(f.grants.getValue("valid")) shouldBe false
            stored().contains("Canonical Fixture Scene") shouldBe false
        } finally {runCatching {account.close()};root.deleteRecursively()}
    }

    // The client policy names its account; a session refuses another account's policy
    // and never deletes on its say-so.
    "a policy for another account is refused" {
        val f=loadDownloadFixture(javaClass)
        val mine=f.allowed;val theirs=mine.copy(accountId="b".repeat(64));val unnamed=mine.copy(accountId=null)
        val policy=AtomicReference<EffectiveClientPolicy?>(mine);val now=AtomicLong(1000000)
        val authority: OfflineDownloadAuthority={policy.get()}
        val scope=OfflineScope("https://offline.download.invalid","production","pinned")
        fun accountCode(block: ()->Any?)=(runCatching(block).exceptionOrNull() as? OfflineAccountException)?.code
        // A session bound to this account admits only its policies.
        val bound=OfflineAccountSession(scope,FileOfflineStorage(Files.createTempDirectory("velvet-bound").toFile()),{now.get()},accountId=f.context.subject)
        bound.admit(mine,now.get())
        accountCode {bound.admit(theirs,now.get())} shouldBe "accountMismatch"
        accountCode {bound.admit(unnamed,now.get())} shouldBe "accountMismatch"
        accountCode {bound.admit(null,now.get())} shouldBe "denied"
        accountCode {OfflineAccountSession(scope,FileOfflineStorage(Files.createTempDirectory("velvet-unbound").toFile()),accountId="not-an-account")} shouldBe "invalid"

        val root=Files.createTempDirectory("velvet-downloads-account").toFile()
        val account=OfflineAccountSession(scope,FileOfflineStorage(root),{now.get()},downloadBytes=f.bytes.size*3L,accountId=f.context.subject,installationId=f.installation)
        try {
            ((runCatching {account.downloads.pinContext(f.context.copy(subject="b".repeat(64)),authority)}.exceptionOrNull() as? OfflineDownloadException)?.code) shouldBe "identity"
            account.downloads.pinContext(f.context,authority)
            val id=account.downloads.add(f.media,f.token,authority,f.scene);account.downloads.run(id,f.transport,authority)
            account.downloads.attachPlaybackGrant(id,f.grants.getValue("valid"))
            // Another account's policy, even one disallowing offline storage, deletes nothing.
            val theirsDenying=theirs.copy(rules=theirs.rules.copy(offlineStorageAllowed=false));policy.set(theirsDenying)
            accountCode {account.enforcePolicy(theirsDenying,now.get())} shouldBe "accountMismatch"
            account.downloads.list().single().downloadedBytes shouldBe f.media.sizeBytes
            // It is no fresh policy for downloads either: no network work under it.
            policy.set(theirs)
            ((runCatching {account.downloads.retry(id,authority)}.exceptionOrNull() as? OfflineDownloadException)?.code) shouldBe "denied"
            // The sync journal refuses it as well.
            ((runCatching {account.sync.enqueue(AccountSyncTarget(AccountSyncTarget.Kind.setting,"visual"),null,"v1:"+"a".repeat(32)+":"+"1".repeat(64),0,
                AccountSyncAuthority(theirs,true),now.get())}.exceptionOrNull() as? AccountSyncException)?.code) shouldBe "denied"
            // The granted download still plays under its own grant.
            account.downloads.open(id,OfflinePlaybackMode.THEATER,{},authority).read(0,4).toList() shouldBe f.bytes.copyOfRange(0,4).toList()
            policy.set(mine)
            account.downloads.list(authority).single().state shouldBe OfflineDownloadState.COMPLETE
        } finally {runCatching {account.close()};root.deleteRecursively()}
    }

    // A policy the session does not admit (another environment, a negative
    // revision, a cache lifetime out of range) is no policy: it deletes nothing, even one
    // that disallows offline storage.
    "a rejected policy deletes nothing" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"rejected-policy")
        try {
            for(rejected in listOf(f.allowed.copy(environment=EffectiveClientPolicy.Environment.demo),f.allowed.copy(revision=-1),f.allowed.copy(cacheTtlSeconds=0),f.allowed.copy(cacheTtlSeconds=301))) {
                runCatching {g.account.enforcePolicy(rejected.copy(rules=rejected.rules.copy(offlineStorageAllowed=false)),g.now.get())}
                g.account.downloads.list().size shouldBe 1 // A rejected policy removed the job.
                g.account.downloads.list().single().downloadedBytes shouldBe f.media.sizeBytes
                (g.stored()["context"]?.isObject==true) shouldBe true // A rejected policy removed the pinned context.
            }
            g.payloadFiles() shouldBe 2
            g.local.read(0,4).toList() shouldBe f.bytes.copyOfRange(0,4).toList()
        } finally {g.close()}
    }

    // The account comes only from an authenticated source (the constructor or
    // the pinned offline context), is restored from storage before any store is used, and
    // a brand-new session without one refuses everything account-scoped.
    "account binding comes only from an authenticated source and survives restart" {
        val f=loadDownloadFixture(javaClass)
        val mine=f.allowed;val theirs=mine.copy(accountId="b".repeat(64))
        val now=AtomicLong(1000000);val authority: OfflineDownloadAuthority={mine}
        val root=Files.createTempDirectory("velvet-binding").toFile()
        val scope=OfflineScope("https://offline.download.invalid","production","binding")
        val visual=AccountSyncTarget(AccountSyncTarget.Kind.setting,"visual");val observed="v1:"+"a".repeat(32)+":"+"1".repeat(64)
        fun accountCode(block: ()->Any?)=(runCatching(block).exceptionOrNull() as? OfflineAccountException)?.code
        fun syncCode(block: ()->Any?)=(runCatching(block).exceptionOrNull() as? AccountSyncException)?.code
        val sessions=mutableListOf<OfflineAccountSession>()
        try {
            val fresh=OfflineAccountSession(scope,FileOfflineStorage(root),{now.get()}).also {sessions+=it}
            fresh.account.accountId shouldBe null
            for(policy in listOf(mine,theirs)) {
                (accountCode {fresh.admit(policy,now.get())}!=null) shouldBe true // An unbound session admitted a policy.
                fresh.account.accountId shouldBe null // A policy bound the session.
                syncCode {fresh.sync.enqueue(visual,null,observed,0,AccountSyncAuthority(policy,true),now.get())} shouldBe "denied"
            }
            // The pinned offline context, fetched over the authenticated connection, binds it.
            fresh.downloads.pinContext(f.context,authority)
            fresh.account.accountId shouldBe f.context.subject
            // A restart restores the binding before the journal is used; a misrouted policy for
            // another account is refused and cannot read this account's journal.
            fresh.retire() // One download manager owns a storage namespace at a time.
            val restarted=OfflineAccountSession(scope,FileOfflineStorage(root),{now.get()}).also {sessions+=it}
            restarted.account.accountId shouldBe f.context.subject
            accountCode {restarted.admit(theirs,now.get())} shouldBe "accountMismatch"
            syncCode {restarted.sync.pending(AccountSyncAuthority(theirs,true),now.get())} shouldBe "denied"
            restarted.sync.enqueue(visual,null,observed,0,AccountSyncAuthority(mine,true),now.get())
            // The binding outlives the pinned context: a storage denial removes the context only.
            restarted.enforcePolicy(mine.copy(rules=mine.rules.copy(offlineStorageAllowed=false)),now.get())
            val name=f.mapper.writeValueAsString(listOf("https://offline.download.invalid","production","binding"))
            val denied=f.mapper.readTree(String(requireNotNull(FileOfflineStorage(root).read(name,"downloads").data)))
            (denied["context"]==null || denied["context"].isNull) shouldBe true
            restarted.retire()
            // The storage scope belongs to that account; constructing it for another is refused.
            accountCode {OfflineAccountSession(scope,FileOfflineStorage(root),accountId="b".repeat(64))} shouldBe "accountMismatch"
            OfflineAccountSession(scope,FileOfflineStorage(root),{now.get()}).also {sessions+=it}.account.accountId shouldBe f.context.subject
        } finally {sessions.forEach {runCatching {it.retire()}};root.deleteRecursively()}
    }

    // A revocation stops playback in memory before any storage write, and
    // keeps it stopped while the deletion fails and across a later failed check.
    "a revocation stops playback even when the deletion cannot be written" {
        val f=loadDownloadFixture(javaClass)
        val failing=AtomicBoolean(false)
        val g=grantedDownload(f,"revocation-write") {storage-> object: OfflineDocumentStorage by storage {
            override fun replace(scope: String, collection: String, revision: Long, data: ByteArray, payloads: Map<String,ByteArray>, livePayloads: Set<String>): Boolean {
                if(failing.get()) throw OfflineStorageException("denied")
                return storage.replace(scope,collection,revision,data,payloads,livePayloads)
            }
        }}
        try {
            g.local.read(0,8).toList() shouldBe f.bytes.copyOfRange(0,8).toList()
            val revokedAll=OfflinePlaybackGrantStatusCheck {_,ids->failing.set(true);ids.associateWith {OfflinePlaybackGrantState.REVOKED}}
            val refused=OfflinePlaybackGrantIssuer {_,_->throw java.io.IOException("offline")}
            val first=runCatching {g.account.downloads.refreshPlaybackGrants(revokedAll,refused,g.authority)}.exceptionOrNull()
            (first!=null && first !is java.io.IOException) shouldBe true // A failed deletion was reported as done.
            g.stops.get() shouldBe 1 // The player kept playing a revoked download.
            runCatching {g.local.read(0,1)}.isFailure shouldBe true
            // A retry while the store still fails (and the server is unreachable) keeps it stopped.
            runCatching {g.account.downloads.refreshPlaybackGrants({_,_->throw java.io.IOException("offline")},refused,g.authority)}.isFailure shouldBe true
            failing.set(false)
            runCatching {g.account.downloads.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority)}.isFailure shouldBe true // A failed retry lifted the revocation.
            runCatching {g.account.downloads.attachPlaybackGrant(g.id,f.grants.getValue("renewed"))}.isFailure shouldBe true // A new grant lifted the revocation.
            // The next retry writes the pending deletion even though the server is still unreachable.
            runCatching {g.account.downloads.refreshPlaybackGrants({_,_->throw java.io.IOException("offline")},refused,g.authority)}
            g.account.downloads.list().single().state shouldBe OfflineDownloadState.DENIED
            g.account.downloads.list().single().downloadedBytes shouldBe 0L
            runCatching {g.account.downloads.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority)}.isFailure shouldBe true
        } finally {failing.set(false);g.close()}
    }

    // A held grant the server leaves out of a successful answer is unknown: the
    // grant goes (the bytes stay) and a new one is asked for.
    "a grant missing from the status answer is dropped" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"omitted-status")
        try {
            val failed=runCatching {g.account.downloads.refreshPlaybackGrants({_,_->emptyMap()},{_,_->throw java.io.IOException("refused")},g.authority)}.exceptionOrNull()
            (failed is java.io.IOException) shouldBe true // No new grant was asked for.
            g.account.downloads.list().single().playbackGrantExpiresAt shouldBe null
            g.account.downloads.list().single().downloadedBytes shouldBe f.media.sizeBytes
            runCatching {g.local.read(0,1)}.isFailure shouldBe true
            ((runCatching {g.account.downloads.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority)}.exceptionOrNull() as? OfflineDownloadException)?.code) shouldBe "authorization"
        } finally {g.close()}
    }

    // Listing without an authority is no fresh policy: once the grant has
    // expired, the catalog snapshot goes.
    "listing without an authority drops a snapshot no grant covers" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"snapshot")
        try {
            g.storedText().contains("Canonical Fixture Scene") shouldBe true
            g.now.set(4000000)
            g.account.downloads.list()
            g.storedText().contains("Canonical Fixture Scene") shouldBe false // The snapshot outlived its grant.
        } finally {g.close()}
    }


    // A binding whose write failed is written again, so a restart
    // after the pinned context is gone still knows the account.
    "a failed binding write is retried" {
        val f=loadDownloadFixture(javaClass)
        val now=AtomicLong(1000000);val authority: OfflineDownloadAuthority={f.allowed}
        val root=Files.createTempDirectory("velvet-binding-retry").toFile()
        val failing=AtomicBoolean(false)
        fun storage(): OfflineDocumentStorage {
            val inner=FileOfflineStorage(root)
            return object: OfflineDocumentStorage by inner {
                override fun replace(scope: String, collection: String, revision: Long, data: ByteArray, payloads: Map<String,ByteArray>, livePayloads: Set<String>): Boolean {
                    if(failing.get() && collection=="account") throw OfflineStorageException("denied")
                    return inner.replace(scope,collection,revision,data,payloads,livePayloads)
                }
            }
        }
        val scope=OfflineScope("https://offline.download.invalid","production","binding-retry")
        try {
            val fresh=OfflineAccountSession(scope,storage(),{now.get()})
            failing.set(true)
            runCatching {fresh.downloads.pinContext(f.context,authority)}.isFailure shouldBe true // A failed binding write was reported as done.
            failing.set(false)
            fresh.downloads.pinContext(f.context,authority)
            fresh.enforcePolicy(f.allowed.copy(rules=f.allowed.rules.copy(offlineStorageAllowed=false)),now.get())
            fresh.retire()
            OfflineAccountSession(scope,storage(),{now.get()}).account.accountId shouldBe f.context.subject // The binding was never written.
        } finally {root.deleteRecursively()}
    }

    // A revoked answer stops playback at once, even when the very next
    // storage read fails.
    "a revoked answer stops playback even when the next read fails" {
        val f=loadDownloadFixture(javaClass)
        val failRead=AtomicBoolean(false)
        val g=grantedDownload(f,"failed-read") {storage-> object: OfflineDocumentStorage by storage {
            override fun read(scope: String, collection: String): OfflineRecord {
                if(failRead.getAndSet(false)) throw OfflineStorageException("denied")
                return storage.read(scope,collection)
            }
        }}
        try {
            val failed=runCatching {g.account.downloads.refreshPlaybackGrants({_,ids->failRead.set(true);ids.associateWith {OfflinePlaybackGrantState.REVOKED}},
                {_,_->throw java.io.IOException("refused")},g.authority)}
            failed.isFailure shouldBe true // A failed read was reported as done.
            g.stops.get() shouldBe 1 // The player kept playing a revoked download.
            runCatching {g.local.read(0,1)}.isFailure shouldBe true
            runCatching {g.account.downloads.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority)}.isFailure shouldBe true
        } finally {g.close()}
    }




    // One download manager owns a storage namespace in the process; a second
    // one for the same storage and scope is refused until the first is retired.
    "a second manager for the same storage is refused" {
        val f=loadDownloadFixture(javaClass)
        val root=Files.createTempDirectory("velvet-single-owner").toFile()
        val scope=OfflineScope("https://offline.download.invalid","production","single-owner")
        fun code(block: ()->Any?)=(runCatching(block).exceptionOrNull() as? OfflineDownloadException)?.code
        try {
            val account=OfflineAccountSession(scope,FileOfflineStorage(root),installationId=f.installation)
            code {OfflineDownloadManager(scope,FileOfflineStorage(root))} shouldBe "alreadyOpen" // A second owner opened the storage.
            code {OfflineAccountSession(scope,FileOfflineStorage(root))} shouldBe "alreadyOpen"
            // Another scope on the same storage is another namespace.
            OfflineDownloadManager(OfflineScope(scope.server,scope.environment,"someone-else"),FileOfflineStorage(root)).retire()
            account.retire()
            OfflineDownloadManager(scope,FileOfflineStorage(root)).retire()
        } finally {root.deleteRecursively()}
    }

    // A callback cannot call back into its manager or session; such a call
    // throws `reentrantOperation` at once instead of re-entering on the same thread.
    "a callback cannot call back into the manager" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"reentry")
        try {
            g.now.set(1500000) // The renewed grant was issued at 1500 s.
            val manager=g.account.downloads;val renewed=f.grants.getValue("renewed")
            val outcomes=mutableListOf<String?>()
            fun code(block: ()->Any?)=runCatching(block).exceptionOrNull().let {(it as? OfflineDownloadException)?.code ?: it?.toString() ?: "ok"}
            manager.refreshPlaybackGrants({_,ids->
                outcomes+=code {manager.attachPlaybackGrant(g.id,renewed)}
                outcomes+=code {g.account.enforcePolicy(f.allowed,g.now.get())}
                outcomes+=code {manager.refreshPlaybackGrants({_,_->emptyMap()},{_,_->""},g.authority)}
                ids.associateWith {OfflinePlaybackGrantState.ACTIVE}
            },{_,_->throw java.io.IOException("refused")},g.authority)
            outcomes shouldBe listOf("reentrantOperation","reentrantOperation","reentrantOperation")
            manager.list(g.authority).single().playbackGrantExpiresAt shouldBe 4000000L // Nothing was replaced.
        } finally {g.close()}
    }

    // A revoked answer stops the reader at once, even while an attach holds
    // the state lock and waits on storage.
    "a revoked answer stops a reader while an attach waits on storage" {
        val f=loadDownloadFixture(javaClass)
        val storage=AtomicReference<PausingStorage>()
        val g=grantedDownload(f,"revoked-during-attach") {PausingStorage(it).also {wrapped->storage.set(wrapped)}}
        val executor=Executors.newFixedThreadPool(2)
        try {
            g.local.close();g.now.set(1500000) // The renewed grant was issued at 1500 s.
            val manager=g.account.downloads;val stopped=CountDownLatch(1)
            manager.open(g.id,OfflinePlaybackMode.THEATER,{stopped.countDown()},g.authority)
            val entered=CountDownLatch(1);val gate=CountDownLatch(1)
            val refresh=executor.submit<Unit> {manager.refreshPlaybackGrants({_,ids->entered.countDown();check(gate.await(30,TimeUnit.SECONDS));ids.associateWith {OfflinePlaybackGrantState.REVOKED}},
                {_,_->throw java.io.IOException("refused")},g.authority)}
            check(entered.await(10,TimeUnit.SECONDS))
            storage.get().pauseRead(1)
            val attach=executor.submit<String?> {outcome {manager.attachPlaybackGrant(g.id,f.grants.getValue("renewed"))}}
            check(storage.get().paused.await(10,TimeUnit.SECONDS)) // The attach holds the state lock, suspended in storage.
            gate.countDown()
            stopped.await(10,TimeUnit.SECONDS) shouldBe true // The revoked answer waited for an attach suspended in storage.
            storage.get().released.countDown()
            attach.get(10,TimeUnit.SECONDS) shouldBe "denied" // A grant was attached to a revoked download.
            refresh.get(10,TimeUnit.SECONDS)
            val row=manager.list(g.authority).single()
            row.state shouldBe OfflineDownloadState.DENIED;row.downloadedBytes shouldBe 0L;row.playbackGrantExpiresAt shouldBe null
        } finally {storage.get()?.released?.countDown();executor.shutdownNow();g.close()}
    }

    // Revocation is terminal for the job, and the revoked grant is refused
    // for any job (a renewal, a retry, a new download of the same media) until it expires,
    // also after a restart.
    "a revoked grant stays refused for every job and after restart" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"tombstone")
        try {
            val manager=g.account.downloads;val valid=f.grants.getValue("valid");val renewed=f.grants.getValue("renewed")
            manager.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.REVOKED}},{_,_->throw java.io.IOException("refused")},g.authority)
            listOf(outcome {manager.renew(g.id,f.token,g.authority)},outcome {manager.retry(g.id,g.authority)},outcome {manager.attachPlaybackGrant(g.id,valid)}) shouldBe
                listOf("denied","denied","denied")
            // Downloading the media again is a new job; the revoked grant is refused for it too.
            val again=manager.add(f.media,f.token,g.authority,f.scene)
            (again!=g.id) shouldBe true // A revoked job was resumed.
            manager.run(again,f.transport,g.authority)
            outcome {manager.attachPlaybackGrant(again,valid)} shouldBe "denied"
            g.now.set(1500000) // The renewed grant was issued at 1500 s.
            manager.attachPlaybackGrant(again,renewed)
            manager.open(again,OfflinePlaybackMode.THEATER,{},g.authority).use {it.read(0,4).toList() shouldBe f.bytes.copyOfRange(0,4).toList()}
            // After a restart the tombstone still refuses it.
            g.account.retire()
            val restarted=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production","tombstone"),FileOfflineStorage(g.root),{g.now.get()},
                downloadBytes=f.bytes.size*3L,installationId=f.installation)
            try {outcome {restarted.downloads.attachPlaybackGrant(again,valid)} shouldBe "denied"} finally {restarted.retire()}
            g.storedText().contains(valid) shouldBe false // The revoked grant itself was stored.
        } finally {g.close()}
    }

    // A refresh started from another thread while a callback runs (a hop
    // the thread-local marker cannot see) fails fast instead of waiting on the refresh lock.
    "a refresh hopped out of a callback fails fast" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"hopped")
        val executor=Executors.newCachedThreadPool()
        try {
            g.now.set(1500000) // The renewed grant was issued at 1500 s.
            val manager=g.account.downloads
            val outcomes=java.util.Collections.synchronizedList(mutableListOf<String>())
            fun hop(label: String) {
                val error=runCatching {executor.submit<Unit> {manager.refreshPlaybackGrants({_,_->emptyMap()},{_,_->""},g.authority)}.get(10,TimeUnit.SECONDS)}.exceptionOrNull()
                outcomes+="$label:"+((error?.cause as? OfflineDownloadException)?.code ?: error?.javaClass?.simpleName ?: "ok")
            }
            // `unknown` drops the grant, so the same refresh asks for a new one.
            manager.refreshPlaybackGrants({_,_->hop("status");emptyMap()},{_,_->hop("issue");f.grants.getValue("renewed")},g.authority)
            outcomes.toList() shouldBe listOf("status:reentrantOperation","issue:reentrantOperation")
            manager.list(g.authority).single().playbackGrantExpiresAt shouldBe 4400000L
        } finally {executor.shutdownNow();g.close()}
    }

    // A manager the app dropped, with a reader still open, is collected and
    // frees its storage namespace; its expiry timer holds it only weakly.
    "a dropped manager with an open reader does not pin its storage" {
        val f=loadDownloadFixture(javaClass)
        val root=Files.createTempDirectory("velvet-dropped").toFile()
        val scope=OfflineScope("https://offline.download.invalid","production","dropped")
        try {
            val dropped=openAndDrop(f,root,scope)
            // Collection has no deterministic trigger on the JVM: allocate, ask for a collection and
            // poll the weak reference. The 30 s bound only fails a test that never collects.
            val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(30)
            while(dropped.get()!=null && System.nanoTime()<deadline) {
                var pressure: List<ByteArray>?=List(16) {ByteArray(1 shl 20)};check(pressure!!.size==16);pressure=null
                System.gc();Thread.sleep(10)
            }
            (dropped.get()==null) shouldBe true // The expiry timer kept a dropped manager alive.
            OfflineDownloadManager(scope,FileOfflineStorage(root)).retire()
        } finally {root.deleteRecursively()}
    }

    // The reader's timer stops playback when the clock goes back behind the
    // highest time seen, as it does at expiry, and checks before its first wait.
    "a clock rollback stops a playing reader" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"rollback")
        try {
            g.local.close();val stopped=CountDownLatch(1)
            g.account.downloads.open(g.id,OfflinePlaybackMode.THEATER,{stopped.countDown()},g.authority)
            g.now.set(999000) // One second behind the last observed time.
            stopped.await(10,TimeUnit.SECONDS) shouldBe true // A clock rollback left the reader playing.
        } finally {g.close()}
    }

    // A revocation that lands while `open` loads the job refuses the open.
    "an open racing a revocation is refused" {
        val f=loadDownloadFixture(javaClass)
        val storage=AtomicReference<PausingStorage>()
        val g=grantedDownload(f,"open-race") {PausingStorage(it).also {wrapped->storage.set(wrapped)}}
        val executor=Executors.newFixedThreadPool(2)
        try {
            val manager=g.account.downloads
            val entered=CountDownLatch(1);val gate=CountDownLatch(1)
            val refresh=executor.submit<Unit> {manager.refreshPlaybackGrants({_,ids->entered.countDown();check(gate.await(30,TimeUnit.SECONDS));ids.associateWith {OfflinePlaybackGrantState.REVOKED}},
                {_,_->throw java.io.IOException("refused")},g.authority)}
            check(entered.await(10,TimeUnit.SECONDS))
            storage.get().pauseRead(3) // open: reconcile, the job, then admission's second load.
            val open=executor.submit<String?> {outcome {manager.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority)}}
            check(storage.get().paused.await(10,TimeUnit.SECONDS))
            gate.countDown()
            // The answer is applied in memory (the reader from setup stops); its write waits for the open's storage call.
            val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(10)
            while(g.stops.get()==0 && System.nanoTime()<deadline) Thread.sleep(5)
            g.stops.get() shouldBe 1
            storage.get().released.countDown()
            open.get(10,TimeUnit.SECONDS) shouldBe "denied" // An open racing a revocation admitted the download.
            refresh.get(10,TimeUnit.SECONDS)
        } finally {storage.get()?.released?.countDown();executor.shutdownNow();g.close()}
    }

    // Revocation follows the grant. While the request about G for job A
    // is out, A is cancelled, the media added again as job B, G attached to B and B opened; the
    // `revoked` answer stops B's reader at once, whether the write is paused or fails.
    "a revoked grant stops a re-added job holding it while the write is paused" {reAddedJobUnderARevokedGrant(javaClass,false)}
    "a revoked grant stops a re-added job holding it when the write fails" {reAddedJobUnderARevokedGrant(javaClass,true)}

    // A validation fence is written before a status request. A revoked
    // answer whose write fails leaves the grant fenced, so after a restart offline it stays
    // unplayable until an answer about it is written. A normal refresh leaves no fence.
    "a fenced grant stays unplayable after a restart until its answer is written" {
        val f=loadDownloadFixture(javaClass)
        val storage=AtomicReference<PausingStorage>()
        val g=grantedDownload(f,"fence") {PausingStorage(it).also {wrapped->storage.set(wrapped)}}
        try {
            g.local.close()
            val refused=OfflinePlaybackGrantIssuer {_,_->throw java.io.IOException("refused")}
            g.account.downloads.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},refused,g.authority)
            (g.stored()["validating"]?.isNull ?: true) shouldBe true // A normal refresh left a fence.
            runCatching {g.account.downloads.refreshPlaybackGrants({_,ids->storage.get().failWrites.set(true);ids.associateWith {OfflinePlaybackGrantState.REVOKED}},refused,g.authority)}
                .isFailure shouldBe true // A failed write was reported as done.
            // The process ends before the write succeeds; it restarts offline.
            g.account.retire();storage.get().failWrites.set(false)
            val restarted=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production","fence"),FileOfflineStorage(g.root),{g.now.get()},
                downloadBytes=f.bytes.size*3L,installationId=f.installation)
            try {
                outcome {restarted.downloads.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority)} shouldBe "denied" // A grant reported revoked played after a restart.
                // Online again, the answer is written and the fence lifted with it.
                restarted.downloads.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.REVOKED}},refused,g.authority)
                val row=restarted.downloads.list().single()
                row.state shouldBe OfflineDownloadState.DENIED;row.downloadedBytes shouldBe 0L
                (g.stored()["validating"]?.isNull ?: true) shouldBe true // The fence outlived the written answer.
            } finally {restarted.retire()}
        } finally {g.close()}
    }

    // An app callback that blocks when the
    // timer stops its reader delays neither another reader's stop nor the manager. Two managers
    // with their own clocks: the blocking callback is entered first, then the other reader stops.
    "a blocking invalidation callback delays no other reader" {
        val f=loadDownloadFixture(javaClass)
        val blocking=grantedDownload(f,"blocking-callback");val other=grantedDownload(f,"blocking-callback-other")
        val release=CountDownLatch(1);val executor=Executors.newSingleThreadExecutor()
        try {
            blocking.local.close();other.local.close()
            val entered=CountDownLatch(1);val stopped=CountDownLatch(1)
            blocking.account.downloads.open(blocking.id,OfflinePlaybackMode.THEATER,{entered.countDown();release.await(20,TimeUnit.SECONDS)},blocking.authority)
            other.account.downloads.open(other.id,OfflinePlaybackMode.THEATER,{stopped.countDown()},other.authority)
            blocking.now.set(999000)
            entered.await(10,TimeUnit.SECONDS) shouldBe true
            other.now.set(999000)
            stopped.await(10,TimeUnit.SECONDS) shouldBe true // A blocking callback delayed another reader's stop.
            runCatching {executor.submit<String?> {outcome {blocking.account.downloads.list()}}.get(10,TimeUnit.SECONDS)}.isSuccess shouldBe true // A blocking callback held the manager.
        } finally {release.countDown();executor.shutdownNow();blocking.close();other.close()}
    }

    // Every write of the downloads document prunes expired tombstones.
    "expired tombstones are pruned by any write" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"prune")
        try {
            val valid=f.grantIds.getValue("valid")
            g.account.downloads.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.REVOKED}},{_,_->throw java.io.IOException("refused")},g.authority)
            g.stored()["revokedGrants"].has(valid) shouldBe true
            g.now.set(4000001) // Past the revoked grant's expiry.
            g.account.downloads.list()
            g.storedText().contains(valid) shouldBe false // An expired tombstone was kept.
        } finally {g.close()}
    }

    // A fence entry stays until its grant's answer is written. A revoked answer
    // whose write failed leaves G fenced; after a restart a replacement H is attached; the next
    // refresh asks about H and the orphaned G, and G stays refused afterwards.
    "a grant left on the fence stays refused after a replacement" {
        val f=loadDownloadFixture(javaClass)
        val storage=AtomicReference<PausingStorage>()
        val g=grantedDownload(f,"orphaned-fence") {PausingStorage(it).also {wrapped->storage.set(wrapped)}}
        try {
            g.local.close();g.now.set(1500000) // The renewed grant was issued at 1500 s.
            val first=f.grantIds.getValue("valid");val second=f.grantIds.getValue("renewed")
            val refused=OfflinePlaybackGrantIssuer {_,_->throw java.io.IOException("refused")}
            runCatching {g.account.downloads.refreshPlaybackGrants({_,ids->storage.get().failWrites.set(true);ids.associateWith {OfflinePlaybackGrantState.REVOKED}},refused,g.authority)}
                .isFailure shouldBe true // A failed write was reported as done.
            g.account.retire();storage.get().failWrites.set(false)
            val restarted=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production","orphaned-fence"),FileOfflineStorage(g.root),{g.now.get()},
                downloadBytes=f.bytes.size*3L,installationId=f.installation)
            try {
                val manager=restarted.downloads
                manager.attachPlaybackGrant(g.id,f.grants.getValue("renewed")) // G is now on no job.
                val calls=java.util.Collections.synchronizedList(mutableListOf<List<String>>())
                manager.refreshPlaybackGrants({_,ids->calls+=ids;mapOf(first to OfflinePlaybackGrantState.REVOKED,second to OfflinePlaybackGrantState.ACTIVE)},refused,g.authority)
                calls.toList() shouldBe listOf(listOf(second,first)) // The orphaned fenced grant was not asked about.
                outcome {manager.attachPlaybackGrant(g.id,f.grants.getValue("valid"))} shouldBe "denied" // A grant reported revoked was attached again.
                manager.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority).use {it.read(0,4).toList() shouldBe f.bytes.copyOfRange(0,4).toList()}
            } finally {restarted.retire()}
        } finally {g.close()}
    }

    // A fence entry another owner wrote survives this manager's failed
    // request (which lifts only its own entries) and is lifted by the answer written later.
    "an orphaned fence outlives a failed request and is lifted by its answer" {
        val f=loadDownloadFixture(javaClass)
        val storage=AtomicReference<PausingStorage>()
        val g=grantedDownload(f,"orphan-lifted") {PausingStorage(it).also {wrapped->storage.set(wrapped)}}
        try {
            g.local.close();g.now.set(1500000) // The renewed grant was issued at 1500 s.
            val first=f.grantIds.getValue("valid")
            val refused=OfflinePlaybackGrantIssuer {_,_->throw java.io.IOException("refused")}
            runCatching {g.account.downloads.refreshPlaybackGrants({_,ids->storage.get().failWrites.set(true);ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},refused,g.authority)}
                .isFailure shouldBe true // A failed write was reported as done.
            g.account.retire();storage.get().failWrites.set(false)
            val restarted=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production","orphan-lifted"),FileOfflineStorage(g.root),{g.now.get()},
                downloadBytes=f.bytes.size*3L,installationId=f.installation)
            try {
                val manager=restarted.downloads
                manager.attachPlaybackGrant(g.id,f.grants.getValue("renewed"))
                runCatching {manager.refreshPlaybackGrants({_,_->throw java.io.IOException("offline")},refused,g.authority)}.isFailure shouldBe true
                val fence=g.stored()["validating"]
                (fence?.fieldNames()?.asSequence()?.toSet() ?: emptySet<String>()) shouldBe setOf(first) // A failed request lifted another owner's entry, or kept its own.
                manager.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},refused,g.authority)
                (g.stored()["validating"]?.isNull ?: true) shouldBe true // An answered orphan stayed fenced.
            } finally {restarted.retire()}
        } finally {g.close()}
    }

    // Timer callbacks run on at most
    // four threads; the rest wait in order and are all delivered. Callbacks hold until released, and
    // the check is on peak concurrency, so a slow fixture thread cannot fail correct code.
    "timer callbacks are bounded and all delivered" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"bounded-callbacks");val sentinel=grantedDownload(f,"bounded-sentinel")
        val release=CountDownLatch(1)
        try {
            g.local.close()
            val running=AtomicInteger();val peak=AtomicInteger();val entered=AtomicInteger();val left=CountDownLatch(12)
            repeat(12) {g.account.downloads.open(g.id,OfflinePlaybackMode.THEATER,{
                peak.accumulateAndGet(running.incrementAndGet(),::maxOf);entered.incrementAndGet()
                release.await();running.decrementAndGet();left.countDown()
            },g.authority)}
            g.now.set(999000) // A rollback: every timer stops its reader.
            awaitCondition(10) {entered.get()>=4} shouldBe true
            timersFired(g,12,sentinel) shouldBe true
            awaitCondition(1) {entered.get()>4} // Gives an unbounded pool time to show itself; not asserted.
            (peak.get()<=4) shouldBe true // More than four timer callbacks ran at once.
            (Thread.getAllStackTraces().keys.count {it.isAlive && it.name=="velvet-offline-invalidated"}<=4) shouldBe true // Callback threads grew past the bound.
            release.countDown()
            left.await(30,TimeUnit.SECONDS) shouldBe true // A queued timer callback was dropped.
            (peak.get()<=4) shouldBe true
        } finally {release.countDown();g.close();sentinel.close()}
    }

    // A timer callback still queued
    // when its manager is retired is not delivered. Another manager's four blocked callbacks fill the
    // shared pool first, so the target's callbacks are queued; a witness callback queued after them
    // shows the queue has reached them.
    "queued timer callbacks are dropped after retire" {
        val f=loadDownloadFixture(javaClass)
        val blocker=grantedDownload(f,"retire-blocker");val target=grantedDownload(f,"retire-target");val witness=grantedDownload(f,"retire-witness")
        val release=CountDownLatch(1)
        try {
            blocker.local.close();target.local.close() // The witness's own reader keeps ticking: it shows when the timer thread moved on.
            val blocked=AtomicInteger();val delivered=AtomicInteger();val witnessed=CountDownLatch(1)
            repeat(4) {blocker.account.downloads.open(blocker.id,OfflinePlaybackMode.THEATER,{blocked.incrementAndGet();release.await()},blocker.authority)}
            blocker.now.set(999000)
            awaitCondition(10) {blocked.get()>=4} shouldBe true
            repeat(2) {target.account.downloads.open(target.id,OfflinePlaybackMode.THEATER,{delivered.incrementAndGet()},target.authority)}
            target.now.set(999000)
            timersFired(target,2,witness) shouldBe true // Both callbacks are queued now.
            target.account.retire()
            witness.account.downloads.open(witness.id,OfflinePlaybackMode.THEATER,{witnessed.countDown()},witness.authority)
            witness.now.set(999000)
            release.countDown()
            witnessed.await(30,TimeUnit.SECONDS) shouldBe true
            delivered.get() shouldBe 0 // A queued timer callback ran after the manager was retired.
        } finally {release.countDown();blocker.close();target.close();witness.close()}
    }

    // A status request carries at most 1000 ids; more are sent in batches, each
    // answered and lifted.
    "status requests are batched and every batch is lifted" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"batched")
        try {
            g.local.close();g.injectFence(1500)
            val calls=java.util.Collections.synchronizedList(mutableListOf<List<String>>())
            g.account.downloads.refreshPlaybackGrants({_,ids->calls+=ids;ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},{_,_->throw java.io.IOException("refused")},g.authority)
            calls.map {it.size} shouldBe listOf(1000,501)
            calls.flatten().toSet().size shouldBe 1501 // A grant was asked about twice or not at all.
            (g.stored()["validating"]?.isNull ?: true) shouldBe true // An answered batch stayed fenced.
        } finally {g.close()}
    }

    // A failed batch keeps its unanswered entries; the batches before and after it
    // are written.
    "a failed status batch keeps only its entries" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"batch-failure")
        try {
            g.local.close();g.injectFence(2500)
            val calls=java.util.Collections.synchronizedList(mutableListOf<List<String>>())
            runCatching {g.account.downloads.refreshPlaybackGrants({_,ids->calls+=ids;if(calls.size==2)throw java.io.IOException("offline");ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},
                {_,_->throw java.io.IOException("refused")},g.authority)}.isFailure shouldBe true
            calls.map {it.size} shouldBe listOf(1000,1000,501)
            (g.stored()["validating"]?.fieldNames()?.asSequence()?.toSet() ?: emptySet<String>()) shouldBe calls[1].toSet() // The fence after a failed batch is not exactly its entries.
        } finally {g.close()}
    }

    // A manager retired (here from another thread) while a status batch is out
    // sends no further batch, and the refresh throws `closed`.
    "a refresh stops batching once retired" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"retired-batches")
        val executor=Executors.newSingleThreadExecutor()
        try {
            g.local.close();g.injectFence(1001)
            val calls=java.util.Collections.synchronizedList(mutableListOf<List<String>>())
            outcome {g.account.downloads.refreshPlaybackGrants({_,ids->
                calls+=ids;executor.submit {g.account.retire()}.get(10,TimeUnit.SECONDS)
                ids.associateWith {OfflinePlaybackGrantState.ACTIVE}
            },{_,_->throw java.io.IOException("refused")},g.authority)} shouldBe "closed"
            calls.map {it.size} shouldBe listOf(1000) // A batch was sent after the manager was retired.
        } finally {executor.shutdownNow();g.close()}
    }

    // Closing or retiring the session from inside a callback (here an inline
    // reader callback run by a revoked answer) throws `reentrantOperation` and changes nothing.
    "a callback cannot close or retire the session" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"lifecycle")
        try {
            g.local.close()
            val manager=g.account.downloads;val outcomes=java.util.Collections.synchronizedList(mutableListOf<String?>())
            manager.open(g.id,OfflinePlaybackMode.THEATER,{outcomes+=outcome {g.account.close()};outcomes+=outcome {g.account.retire()};outcomes+=outcome {manager.close()}},g.authority)
            manager.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.REVOKED}},{_,_->throw java.io.IOException("refused")},g.authority)
            outcomes.toList() shouldBe listOf("reentrantOperation","reentrantOperation","reentrantOperation")
            g.account.isActive shouldBe true // A callback retired the session.
            manager.list(g.authority).single().state shouldBe OfflineDownloadState.DENIED
        } finally {g.close()}
    }


    // A reader callback run by a revoked answer is under the reentrancy marker,
    // so a refresh from it fails instead of nesting inside the running refresh.
    "a callback from a revoked answer cannot nest a refresh" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"nested-refresh")
        try {
            g.local.close()
            val manager=g.account.downloads;val nested=AtomicReference<String?>()
            manager.open(g.id,OfflinePlaybackMode.THEATER,{nested.set(outcome {manager.refreshPlaybackGrants({_,_->emptyMap()},{_,_->""},g.authority)})},g.authority)
            manager.refreshPlaybackGrants({_,ids->ids.associateWith {OfflinePlaybackGrantState.REVOKED}},{_,_->throw java.io.IOException("refused")},g.authority)
            nested.get() shouldBe "reentrantOperation"
        } finally {g.close()}
    }

    // A reader's expiry is enforced while a status request is out; the timer
    // takes no lock and waits for no network call.
    "expiry stops a reader while a status call is out" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"expiry")
        val executor=Executors.newSingleThreadExecutor()
        try {
            g.local.close()
            val manager=g.account.downloads;val stopped=CountDownLatch(1)
            g.now.set(3999999) // One millisecond before the grant expires.
            manager.open(g.id,OfflinePlaybackMode.THEATER,{stopped.countDown()},g.authority)
            val entered=CountDownLatch(1);val gate=CountDownLatch(1)
            val refresh=executor.submit<Unit> {manager.refreshPlaybackGrants({_,ids->entered.countDown();check(gate.await(20,TimeUnit.SECONDS));ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},
                {_,_->throw java.io.IOException("refused")},g.authority)}
            check(entered.await(10,TimeUnit.SECONDS))
            g.now.set(4000000)
            stopped.await(10,TimeUnit.SECONDS) shouldBe true // Expiry waited for a status request in flight.
            gate.countDown()
            runCatching {refresh.get(10,TimeUnit.SECONDS)}
        } finally {executor.shutdownNow();g.close()}
    }

    // Opening a download does not wait for a status request in flight.
    "open is not blocked by an outstanding status call" {
        val f=loadDownloadFixture(javaClass)
        val g=grantedDownload(f,"open-while-asking")
        val executor=Executors.newFixedThreadPool(2)
        try {
            val manager=g.account.downloads
            val entered=CountDownLatch(1);val gate=CountDownLatch(1)
            val refresh=executor.submit<Unit> {manager.refreshPlaybackGrants({_,ids->entered.countDown();check(gate.await(30,TimeUnit.SECONDS));ids.associateWith {OfflinePlaybackGrantState.ACTIVE}},
                {_,_->throw java.io.IOException("refused")},g.authority)}
            check(entered.await(10,TimeUnit.SECONDS))
            runCatching {executor.submit<Unit> {manager.open(g.id,OfflinePlaybackMode.THEATER,{},g.authority);manager.list(g.authority)}.get(10,TimeUnit.SECONDS)}.isSuccess shouldBe true // Opening waited for a status request in flight.
            gate.countDown()
            refresh.get(10,TimeUnit.SECONDS)
        } finally {executor.shutdownNow();g.close()}
    }
})

private class DownloadFixture(val mapper: com.fasterxml.jackson.databind.ObjectMapper, val context: OfflineAuthorizationContext, val media: OfflineMediaIdentity,
    val token: String, val installation: String, val grants: Map<String,String>, val grantIds: Map<String,String>, val bytes: ByteArray,
    val scene: CanonicalScene, val allowed: EffectiveClientPolicy, val transport: OfflineDownloadTransport)

private fun loadDownloadFixture(owner: Class<*>): DownloadFixture {
    val mapper=jacksonObjectMapper().findAndRegisterModules()
    val fixture=mapper.readTree(owner.getResourceAsStream("/offline-download.json"))
    val context=mapper.treeToValue(fixture["context"],OfflineAuthorizationContext::class.java)
    val media=mapper.treeToValue(fixture["media"],OfflineMediaIdentity::class.java)
    val bytes=ByteArray(fixture["recipe"]["sizeBytes"].asInt()) {(it%251).toByte()}
    val source=mapper.readTree(owner.getResourceAsStream("/canonical-scene.json"))
    (source as com.fasterxml.jackson.databind.node.ObjectNode).put("id",media.sceneId)
    (source["library"] as com.fasterxml.jackson.databind.node.ObjectNode).put("id",media.libraryId)
    val edition=source["editions"][0] as com.fasterxml.jackson.databind.node.ObjectNode;edition.put("id",media.editionId)
    val presentation=edition["presentations"][0] as com.fasterxml.jackson.databind.node.ObjectNode;presentation.put("id",media.presentationId)
    val rendition=presentation["renditions"][0] as com.fasterxml.jackson.databind.node.ObjectNode;rendition.put("id",media.renditionId)
    (rendition["blob"] as com.fasterxml.jackson.databind.node.ObjectNode).put("sha256",media.sha256).put("sizeBytes",media.sizeBytes)
    val template: EffectiveClientPolicy=mapper.readValue(owner.getResourceAsStream("/offline-cache-policy.json"))
    val allowed=template.copy(expiresAt=OffsetDateTime.parse("1970-01-01T00:30:00Z"),accountId=context.subject,rules=template.rules.copy(downloadsAllowed=true,originalMediaAllowed=true,
        maxDownloadBytes=bytes.size*3L,allowedRenditionClasses=setOf(ClientPolicyRules.AllowedRenditionClasses.original,ClientPolicyRules.AllowedRenditionClasses.offline)))
    val transport=OfflineDownloadTransport {request,_->
        val start=request.offset.toInt();val end=start+request.length
        OfflineDownloadResponse(206,"bytes $start-${end-1}/${bytes.size}",request.length.toLong(),null,bytes.copyOfRange(start,end).inputStream())
    }
    fun strings(node: com.fasterxml.jackson.databind.JsonNode)=node.fields().asSequence().associate {it.key to it.value.asText()}
    return DownloadFixture(mapper,context,media,fixture["token"].asText(),fixture["installationId"].asText(),strings(fixture["offlineGrants"]),strings(fixture["offlineGrantIds"]),
        bytes,mapper.treeToValue(source,CanonicalScene::class.java),allowed,transport)
}

/** A completed, granted download in a fresh file-backed session, with an open reader. */
private class GrantedDownload(val account: OfflineAccountSession, val id: String, val local: OfflineLocalMedia, val now: AtomicLong,
    val stops: java.util.concurrent.atomic.AtomicInteger, val authority: OfflineDownloadAuthority, val root: java.io.File, private val name: String,
    private val mapper: com.fasterxml.jackson.databind.ObjectMapper, val timerReads: AtomicInteger, val rolledReads: AtomicInteger) {
    /** Adds [count] fence entries another owner wrote (for grants no job holds) to the stored document. */
    fun injectFence(count: Int): List<String> {
        val storage=FileOfflineStorage(root);val record=storage.read(name,"downloads")
        val doc=mapper.readTree(requireNotNull(record.data)) as com.fasterxml.jackson.databind.node.ObjectNode
        val fence=(doc["validating"] as? com.fasterxml.jackson.databind.node.ObjectNode) ?: doc.putObject("validating")
        val owner=java.util.UUID.randomUUID().toString();val ids=List(count) {java.util.UUID.randomUUID().toString()}
        ids.forEach {fence.putObject(it).put("job",java.util.UUID.randomUUID().toString()).put("expiresAt",4000000L).put("owner",owner)}
        val live=doc["jobs"].flatMap {job->job["chunks"].map {it["id"].asText()}}.toSet()
        check(storage.replace(name,"downloads",record.revision,mapper.writeValueAsBytes(doc),emptyMap(),live))
        return ids
    }
    fun storedText()=String(requireNotNull(FileOfflineStorage(root).read(name,"downloads").data))
    fun stored(): com.fasterxml.jackson.databind.JsonNode=mapper.readTree(storedText())
    fun payloadFiles()=root.walkTopDown().filter {it.isFile && it.parentFile.name.endsWith(".payloads")}.count()
    fun close() {runCatching {account.close()};root.deleteRecursively()}
}

private fun grantedDownload(f: DownloadFixture, scopeAccount: String, wrap: (OfflineDocumentStorage)->OfflineDocumentStorage={it}): GrantedDownload {
    val now=AtomicLong(1000000);val stops=java.util.concurrent.atomic.AtomicInteger()
    val authority: OfflineDownloadAuthority={f.allowed}
    val root=Files.createTempDirectory("velvet-granted").toFile()
    // Reads on the expiry timer thread are counted, and those of a rolled-back clock separately.
    val timerReads=AtomicInteger();val rolledReads=AtomicInteger()
    val clock={val value=now.get();if(Thread.currentThread().name=="velvet-offline-expiry") {timerReads.incrementAndGet();if(value<1000000)rolledReads.incrementAndGet()};value}
    val account=OfflineAccountSession(OfflineScope("https://offline.download.invalid","production",scopeAccount),wrap(FileOfflineStorage(root)),clock,
        downloadBytes=f.bytes.size*3L,installationId=f.installation)
    account.downloads.pinContext(f.context,authority)
    val id=account.downloads.add(f.media,f.token,authority,f.scene);account.downloads.run(id,f.transport,authority)
    account.downloads.attachPlaybackGrant(id,f.grants.getValue("valid"))
    val local=account.downloads.open(id,OfflinePlaybackMode.THEATER,{stops.incrementAndGet()},authority)
    return GrantedDownload(account,id,local,now,stops,authority,root,f.mapper.writeValueAsString(listOf("https://offline.download.invalid","production",scopeAccount)),f.mapper,timerReads,rolledReads)
}

/** "ok", or the download error's code, or the error's text. */
private fun outcome(block: ()->Any?): String? = runCatching(block).exceptionOrNull().let {(it as? OfflineDownloadException)?.code ?: it?.toString() ?: "ok"}

/** Holds the [pauseRead]th read from arming until [released] opens; fails writes while [failWrites]. */
private class PausingStorage(private val inner: OfflineDocumentStorage) : OfflineDocumentStorage by inner {
    val failWrites=AtomicBoolean(false)
    override fun replace(scope: String, collection: String, revision: Long, data: ByteArray, payloads: Map<String,ByteArray>, livePayloads: Set<String>): Boolean {
        if(failWrites.get()) throw OfflineStorageException("denied")
        return inner.replace(scope,collection,revision,data,payloads,livePayloads)
    }
    private val reads=AtomicInteger(0)
    @Volatile private var pauseAt=0
    val paused=CountDownLatch(1);val released=CountDownLatch(1)
    fun pauseRead(number: Int) {reads.set(0);pauseAt=number}
    override fun read(scope: String, collection: String): OfflineRecord {
        if(pauseAt>0 && reads.incrementAndGet()==pauseAt) {pauseAt=0;paused.countDown();check(released.await(30,TimeUnit.SECONDS))}
        return inner.read(scope,collection)
    }
}

/** Opens a reader on a granted download, then drops every reference but a weak one to its manager. */
private fun openAndDrop(f: DownloadFixture, root: java.io.File, scope: OfflineScope): java.lang.ref.WeakReference<OfflineDownloadManager> {
    val authority: OfflineDownloadAuthority={f.allowed}
    val account=OfflineAccountSession(scope,FileOfflineStorage(root),{1000000L},downloadBytes=f.bytes.size*3L,installationId=f.installation)
    account.downloads.pinContext(f.context,authority)
    val id=account.downloads.add(f.media,f.token,authority,f.scene);account.downloads.run(id,f.transport,authority)
    account.downloads.attachPlaybackGrant(id,f.grants.getValue("valid"))
    account.downloads.open(id,OfflinePlaybackMode.THEATER,{},authority)
    return java.lang.ref.WeakReference(account.downloads)
}

/** For a paused or a failing write of the revoked answer. */
private fun reAddedJobUnderARevokedGrant(owner: Class<*>, failWrite: Boolean) {
    val f=loadDownloadFixture(owner)
    val storage=AtomicReference<PausingStorage>()
    val g=grantedDownload(f,if(failWrite) "re-added-failing" else "re-added-paused") {PausingStorage(it).also {wrapped->storage.set(wrapped)}}
    val executor=Executors.newSingleThreadExecutor()
    try {
        g.local.close()
        val manager=g.account.downloads;val valid=f.grants.getValue("valid")
        val entered=CountDownLatch(1);val gate=CountDownLatch(1);val stopped=CountDownLatch(1)
        val refresh=executor.submit<Unit> {manager.refreshPlaybackGrants({_,ids->
            entered.countDown();check(gate.await(30,TimeUnit.SECONDS))
            if(failWrite) storage.get().failWrites.set(true) else storage.get().pauseRead(1)
            ids.associateWith {OfflinePlaybackGrantState.REVOKED}
        },{_,_->throw java.io.IOException("refused")},g.authority)}
        check(entered.await(10,TimeUnit.SECONDS))
        manager.cancel(g.id)
        val second=manager.add(f.media,f.token,g.authority,f.scene);manager.run(second,f.transport,g.authority)
        manager.attachPlaybackGrant(second,valid)
        val reader=manager.open(second,OfflinePlaybackMode.THEATER,{stopped.countDown()},g.authority)
        reader.read(0,4).toList() shouldBe f.bytes.copyOfRange(0,4).toList()
        gate.countDown()
        stopped.await(10,TimeUnit.SECONDS) shouldBe true // A job holding the revoked grant kept playing.
        runCatching {reader.read(0,1)}.isFailure shouldBe true // A reader of the revoked grant returned bytes.
        if(failWrite) {
            runCatching {refresh.get(10,TimeUnit.SECONDS)}.isFailure shouldBe true // A failed write was reported as done.
            storage.get().failWrites.set(false)
        } else {
            check(storage.get().paused.await(10,TimeUnit.SECONDS));storage.get().released.countDown()
            refresh.get(10,TimeUnit.SECONDS)
        }
        runCatching {manager.open(second,OfflinePlaybackMode.THEATER,{},g.authority)}.isFailure shouldBe true // Opened a job holding a revoked grant.
        val row=manager.list(g.authority).single()
        row.state shouldBe OfflineDownloadState.DENIED;row.downloadedBytes shouldBe 0L
    } finally {storage.get()?.released?.countDown();executor.shutdownNow();g.close()}
}

/** Polls [condition] until it holds or [seconds] pass (a failure bound only). */
private fun awaitCondition(seconds: Long, condition: ()->Boolean): Boolean {
    val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(seconds)
    while(System.nanoTime()<deadline) {if(condition())return true;Thread.sleep(5)}
    return condition()
}

/** Waits until [readers] timers of [target] have read its rolled-back clock, then for a later tick of
 * [sentinel] (an open reader with a steady clock): timers share one thread, so every earlier tick,
 * which stops its reader and queues its callback, has finished. */
private fun timersFired(target: GrantedDownload, readers: Int, sentinel: GrantedDownload): Boolean {
    if(!awaitCondition(10) {target.rolledReads.get()>=readers}) return false
    val seen=sentinel.timerReads.get()
    return awaitCondition(10) {sentinel.timerReads.get()>seen}
}
