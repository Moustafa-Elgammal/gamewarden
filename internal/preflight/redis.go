package preflight

import (
	"errors"
	"strings"

	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"

	"github.com/Moustafa-Elgammal/gamewarden/internal/redisconf"
)

const (
	checkPing     = "Redis answers PING"
	checkAOF      = "Redis writes an append only file"
	checkEviction = "Redis never evicts keys (noeviction)"
)

func (r *runner) redis() {
	const area = "redis"
	rest := []string{checkAOF, checkEviction}
	all := append([]string{checkPing}, rest...)
	if r.o.RedisAddr == "" {
		r.skip(area, all, "--redis-addr is missing", "give it: without Redis, limits and caps are lost at every restart")
		return
	}
	opts, err := redisconf.Config{
		Addr: r.o.RedisAddr, Username: r.o.RedisUsername, Password: r.o.RedisPassword, TLS: r.o.RedisTLS, CAFile: r.o.RedisTLSCAFile,
	}.Options()
	if err != nil { // names the setting, never its value
		r.blocked(area, all, err.Error(), "repair the setting. The gateway does not start with it either")
		return
	}
	if r.late(area, all...) {
		return
	}
	// One try, and nothing on the wire but the sign-in, PING and INFO.
	opts.MaxRetries, opts.DialerRetries, opts.PoolSize = -1, 1, 1
	opts.ContextTimeoutEnabled, opts.DisableIdentity = true, true
	opts.MaintNotificationsConfig = &maintnotifications.Config{Mode: maintnotifications.ModeDisabled}
	if opts.TLSConfig != nil && opts.TLSConfig.RootCAs == nil {
		opts.TLSConfig.RootCAs = r.roots
	}
	rdb := redis.NewClient(opts)
	defer func() { _ = rdb.Close() }()

	if err := rdb.Ping(r.ctx).Err(); err != nil {
		remedy := "check --redis-addr and --redis-tls, and that Redis can be reached from here"
		if isReply(err) {
			remedy = "check --redis-username and GAMEWARDEN_REDIS_PASSWORD"
		}
		r.add(area, checkPing, Fix, reduceRedis(err).Error(), remedy)
		r.skip(area, rest, "Redis did not answer PING", "repair the connection first")
		return
	}
	r.pass(area, checkPing, "")
	r.redisAnswers = true

	r.info(rdb, "persistence", checkAOF, "aof_enabled", func(v string) {
		if v == "1" {
			r.pass(area, checkAOF, "")
			return
		}
		r.add(area, checkAOF, Review, "it is off, so a restart loses caps, and stops too unless the gateway records them in Postgres",
			"set appendonly yes, or accept that and say so in your runbook")
	})
	r.info(rdb, "memory", checkEviction, "maxmemory_policy", func(v string) {
		if v == "noeviction" {
			r.pass(area, checkEviction, "")
			return
		}
		r.add(area, checkEviction, Fix, "another policy is set, so a full Redis silently lifts caps", "set maxmemory-policy noeviction")
	})
}

// info reads one field of an INFO section and hands it to judge.
func (r *runner) info(rdb *redis.Client, section, check, field string, judge func(string)) {
	const area = "redis"
	const remedy = "look it up where Redis is set up, or let the user run INFO"
	if r.late(area, check) {
		return
	}
	text, err := rdb.Info(r.ctx, section).Result()
	switch {
	case err != nil && isReply(err): // an ACL without INFO, or a managed Redis that hides it
		r.add(area, check, Review, "Redis refuses INFO to this user", remedy)
		return
	case err != nil:
		r.add(area, check, Fix, reduceRedis(err).Error(), "check the connection to Redis")
		return
	}
	for line := range strings.Lines(text) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), field+":"); ok {
			judge(v)
			return
		}
	}
	r.add(area, check, Review, "INFO does not show it", remedy)
}

// isReply reports whether Redis answered, with an error.
func isReply(err error) bool {
	var re redis.Error
	return errors.As(err, &re)
}

func reduceRedis(err error) error {
	if !isReply(err) {
		return reduce(err)
	}
	for _, p := range []string{"NOAUTH", "WRONGPASS", "NOPERM"} {
		if strings.HasPrefix(err.Error(), p) {
			return errors.New("the user or the password was refused")
		}
	}
	return errors.New("it answered with an error")
}
