package app.velvet.sdk

import app.velvet.sdk.infrastructure.Serializer
import app.velvet.sdk.models.AccountSyncMutation
import app.velvet.sdk.models.AccountSyncTarget
import io.kotlintest.shouldBe
import io.kotlintest.specs.StringSpec

class AccountSyncWireFixtureTest : StringSpec({
    "a delete preserves the required explicit null on the actual SDK serializer" {
        val mutation = AccountSyncMutation(
            target = AccountSyncTarget(kind = AccountSyncTarget.Kind.playlist, id = "list-a"),
            clearGeneration = 0, operationId = "operation-a", expectedRevision = "v1:" + "a".repeat(32) + ":" + "b".repeat(64),
            value = null,
        )
        val encoded = Serializer.jacksonObjectMapper.writeValueAsBytes(mutation)
        val decoded = Serializer.jacksonObjectMapper.readTree(encoded)
        decoded.has("value") shouldBe true
        decoded["value"].isNull shouldBe true
    }
})
