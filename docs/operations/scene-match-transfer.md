# Scene match transfer

Use `velvet-scene-match-transfer` to copy scene provider matches between libraries whose scenes
share the same video bytes. Review the preview for attachments and conflicts. Core schedules a
metadata refresh for each transferred match with a configured outbound provider.

Run the commands from your Compose deployment with a Core image that includes the tool. The
one-off container uses the Core service's `VELVET_DATABASE_DSN`.

## Preview and apply

1. Stop Core and Web. Leave PostgreSQL running.

   ```sh
   docker compose stop velvet-web velvet-server
   ```

2. Disconnect other database clients and wait for their sessions to close. Apply and undo refuse
   to start while another client is connected. If your Compose deployment uses the default database
   and role, this command should print `0`.

   ```sh
   docker compose exec -T postgres psql -U velvet -d velvet -Atc \
     "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
       AND backend_type = 'client backend' AND pid <> pg_backend_pid()"
   ```

3. Set `SOURCE_LIBRARY_ID` and `TARGET_LIBRARY_ID` to the two library IDs. Save and review the JSON
   preview. The summary goes to stderr.

   ```sh
   docker compose run --rm --no-deps --entrypoint /velvet-scene-match-transfer velvet-server \
     --source-library "$SOURCE_LIBRARY_ID" --target-library "$TARGET_LIBRARY_ID" \
     > scene-match-transfer-preview.json
   ```

4. Keep Core stopped and apply the reviewed file. If the inputs have changed, generate and review
   a fresh preview. Save the apply report and its `eventId` for undo.

   ```sh
   docker compose run --rm --no-deps \
     --volume "$PWD/scene-match-transfer-preview.json:/transfer-preview.json:ro" \
     --entrypoint /velvet-scene-match-transfer velvet-server \
     --apply-preview /transfer-preview.json > scene-match-transfer-applied.json
   ```

5. Start Core and Web.

   ```sh
   docker compose start velvet-server velvet-web
   ```

## Undo

Stop Core and Web again and wait for the database client count to reach zero. Set
`TRANSFER_EVENT_ID` to the `eventId` from the apply report.

```sh
docker compose run --rm --no-deps --entrypoint /velvet-scene-match-transfer velvet-server \
  --undo-event "$TRANSFER_EVENT_ID" > scene-match-transfer-undone.json
```

Undo restores the prior refresh schedule and retracts the transferred matches and their resulting
metadata. If a scene identity or its refresh target was independently changed after apply, the tool
refuses the undo. Start Core and Web after the maintenance window.
