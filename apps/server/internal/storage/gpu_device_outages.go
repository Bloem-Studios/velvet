package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

const gpuDeviceOutagesSetting = "gpu-device-outages.v1"

// LoadGPUDeviceOutages returns the start of each outage awaiting recovery.
func (database *Database) LoadGPUDeviceOutages(ctx context.Context) (map[string]time.Time, error) {
	raw, found, err := database.ServerSetting(ctx, gpuDeviceOutagesSetting)
	if err != nil || !found {
		return nil, err
	}
	var outages map[string]time.Time
	if err := json.Unmarshal([]byte(raw), &outages); err != nil {
		return nil, fmt.Errorf("decode GPU outage clocks: %w", err)
	}
	return outages, nil
}

// SaveGPUDeviceOutages replaces the shared breaker's recorded outage clocks.
func (database *Database) SaveGPUDeviceOutages(ctx context.Context, outages map[string]time.Time) error {
	raw, err := json.Marshal(outages)
	if err != nil {
		return err
	}
	_, err = database.sql.ExecContext(ctx, database.bind(`INSERT INTO server_settings (key,value,updated_at)
		VALUES (?,?,?) ON CONFLICT (key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`),
		gpuDeviceOutagesSetting, string(raw), formatTime(time.Now()))
	return err
}
