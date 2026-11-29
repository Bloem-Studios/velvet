package jobs

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ResourceAdmission uses Linux PSI stall time, not load average or Go heap size.
// Missing metrics are unknown, never interpreted as memory exhaustion. Existing
// fixed worker caps remain the fallback on other systems. Cgroup-v2 readings
// describe this container; proc PSI is used only when cgroup PSI is unavailable.
func ResourceAdmission(stallPercent, memoryPercent float64, publish func([]string)) func(context.Context) string {
	if stallPercent <= 0 || stallPercent > 100 {
		stallPercent = 20
	}
	if memoryPercent <= 0 || memoryPercent > 100 {
		memoryPercent = 90
	}
	var mu sync.Mutex
	var next time.Time
	var cached string
	return func(context.Context) string {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().Before(next) {
			return cached
		}
		next = time.Now().Add(2 * time.Second)
		cached = ""
		readings := []string{"Sampled at " + time.Now().UTC().Format(time.RFC3339)}
		for _, resource := range []string{"memory", "io", "cpu"} {
			origin := "container"
			data, err := os.ReadFile("/sys/fs/cgroup/" + resource + ".pressure")
			if err != nil {
				origin = "host"
				data, err = os.ReadFile("/proc/pressure/" + resource)
			}
			if err != nil {
				readings = append(readings, resource+" stall time: unavailable")
				continue
			}
			if value, ok := pressureAverage(string(data)); ok {
				readings = append(readings, fmt.Sprintf("%s stall time (%s): %.1f%%", resource, origin, value))
				if value >= stallPercent && cached == "" {
					cached = fmt.Sprintf("Background work deferred: %s stall time %.1f%% (limit %.1f%%).", resource, value, stallPercent)
				}
			} else {
				readings = append(readings, resource+" stall time: unavailable")
			}
		}
		current, currentErr := os.ReadFile("/sys/fs/cgroup/memory.current")
		maximum, maximumErr := os.ReadFile("/sys/fs/cgroup/memory.max")
		used, usedErr := strconv.ParseFloat(strings.TrimSpace(string(current)), 64)
		limit, limitErr := strconv.ParseFloat(strings.TrimSpace(string(maximum)), 64)
		// Reclaimable page cache is not sustained application memory pressure.
		stats, statsErr := os.ReadFile("/sys/fs/cgroup/memory.stat")
		inactive, known := inactiveFileBytes(string(stats))
		if currentErr == nil && maximumErr == nil && usedErr == nil && limitErr == nil && statsErr == nil && known && limit > 0 && used >= inactive {
			readings = append(readings, fmt.Sprintf("Container working-set estimate: %.1f%%", (used-inactive)/limit*100))
			if (used-inactive)/limit*100 >= memoryPercent {
				cached = fmt.Sprintf("Background work deferred: container working-set estimate %.1f%% (limit %.1f%%).", (used-inactive)/limit*100, memoryPercent)
			}
		} else {
			readings = append(readings, "Container working-set estimate: unavailable (missing or unlimited cgroup metrics)")
		}
		if publish != nil {
			publish(readings)
		}
		return cached
	}
}

func inactiveFileBytes(data string) (float64, bool) {
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "inactive_file" {
			value, err := strconv.ParseFloat(fields[1], 64)
			return value, err == nil && value >= 0
		}
	}
	return 0, false
}

func pressureAverage(data string) (float64, bool) {
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "some" {
			continue
		}
		for _, field := range fields[1:] {
			if strings.HasPrefix(field, "avg10=") {
				value, err := strconv.ParseFloat(strings.TrimPrefix(field, "avg10="), 64)
				return value, err == nil && value >= 0 && value <= 100
			}
		}
	}
	return 0, false
}
