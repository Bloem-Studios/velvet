package metadata

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OpenRedisCache connects to Redis or Valkey. Search and lookup bodies are stored
// under digest keys and expire with the metadata cache TTL.
func OpenRedisCache(rawURL string) (*redisCache, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "redis" && parsed.Scheme != "rediss") {
		return nil, fmt.Errorf("metadata cache URL must be redis://host:port")
	}
	if parsed.Scheme == "rediss" {
		return nil, fmt.Errorf("metadata cache URL must be redis://host:port")
	}
	password, _ := parsed.User.Password()
	cache := &redisCache{address: parsed.Host, password: password}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := cache.ping(ctx); err != nil {
		return nil, err
	}
	return cache, nil
}

type redisCache struct {
	address  string
	password string
	mu       sync.Mutex
	conn     net.Conn
	reader   *bufio.Reader
}

func (cache *redisCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	reply, err := cache.command(ctx, "GET", key)
	if err != nil {
		return nil, false, err
	}
	if reply.null {
		return nil, false, nil
	}
	return reply.bulk, true, nil
}

func (cache *redisCache) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	seconds := int(ttl.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	_, err := cache.command(ctx, "SET", key, string(value), "EX", strconv.Itoa(seconds))
	return err
}

func (cache *redisCache) ping(ctx context.Context) error {
	_, err := cache.command(ctx, "PING")
	return err
}

type redisReply struct {
	bulk []byte
	null bool
}

func (cache *redisCache) command(ctx context.Context, args ...string) (redisReply, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err := cache.ensure(ctx); err != nil {
		return redisReply{}, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = cache.conn.SetDeadline(deadline)
	} else {
		_ = cache.conn.SetDeadline(time.Now().Add(2 * time.Second))
	}
	if err := writeRedisCommand(cache.conn, args...); err != nil {
		cache.closeLocked()
		return redisReply{}, err
	}
	reply, err := readRedisReply(cache.reader)
	if err != nil {
		cache.closeLocked()
		return redisReply{}, err
	}
	return reply, nil
}

func (cache *redisCache) ensure(ctx context.Context) error {
	if cache.conn != nil {
		return nil
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", cache.address)
	if err != nil {
		return fmt.Errorf("connect metadata cache: %w", err)
	}
	cache.conn = conn
	cache.reader = bufio.NewReader(conn)
	if cache.password == "" {
		return nil
	}
	if err := writeRedisCommand(conn, "AUTH", cache.password); err != nil {
		cache.closeLocked()
		return err
	}
	if _, err := readRedisReply(cache.reader); err != nil {
		cache.closeLocked()
		return fmt.Errorf("authenticate metadata cache: %w", err)
	}
	return nil
}

func (cache *redisCache) closeLocked() {
	if cache.conn != nil {
		_ = cache.conn.Close()
	}
	cache.conn = nil
	cache.reader = nil
}

func writeRedisCommand(writer io.Writer, args ...string) error {
	if _, err := fmt.Fprintf(writer, "*%d\r\n", len(args)); err != nil {
		return err
	}
	for _, arg := range args {
		if _, err := fmt.Fprintf(writer, "$%d\r\n%s\r\n", len(arg), arg); err != nil {
			return err
		}
	}
	return nil
}

func readRedisReply(reader *bufio.Reader) (redisReply, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return redisReply{}, err
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return redisReply{}, fmt.Errorf("metadata cache returned an empty reply")
	}
	switch line[0] {
	case '+':
		return redisReply{bulk: []byte(line[1:])}, nil
	case '-':
		return redisReply{}, fmt.Errorf("metadata cache: %s", line[1:])
	case ':':
		return redisReply{bulk: []byte(line[1:])}, nil
	case '$':
		size, err := strconv.Atoi(line[1:])
		if err != nil {
			return redisReply{}, err
		}
		if size < 0 {
			return redisReply{null: true}, nil
		}
		payload := make([]byte, size+2)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return redisReply{}, err
		}
		return redisReply{bulk: payload[:size]}, nil
	default:
		return redisReply{}, fmt.Errorf("metadata cache returned an unsupported reply")
	}
}
