package store

import "github.com/valkey-io/valkey-go"

// Every script shares KEYS[1..5] (epoch, revision, last maintenance, warm-up
// deadline, Valkey run ID) and ARGV[1..3] (lease TTL ms, maximum maintenance
// gap ms, candidate epoch). Scripts validate arguments before writing anything.
// The shebang makes Valkey reject a whole script up front when out of memory.
const prelude = `#!lua
local ttl = tonumber(ARGV[1])
local max_gap = tonumber(ARGV[2])
if not ttl or ttl <= 0 or not max_gap or max_gap <= 0 or not ARGV[3] or ARGV[3] == '' then
  return {'invalid'}
end

local function present(first, last)
  for i = first, last do
    if not ARGV[i] or ARGV[i] == '' then return false end
  end
  return true
end

-- A new epoch means earlier state may be lost: the data is missing or the
-- Valkey process changed. A maintenance gap means renewals may have been missed.
-- Both start a warm-up during which discovery is not authoritative.
local function ensure()
  local t = redis.call('TIME')
  local now = t[1] * 1000 + math.floor(t[2] / 1000)
  local run = string.match(redis.call('INFO', 'server'), 'run_id:(%x+)')
  local epoch = redis.call('GET', KEYS[1])
  local last = tonumber(redis.call('GET', KEYS[3]))
  local warm = tonumber(redis.call('GET', KEYS[4])) or 0
  if not epoch or redis.call('GET', KEYS[5]) ~= run then
    epoch = ARGV[3]
    redis.call('SET', KEYS[1], epoch)
    redis.call('INCR', KEYS[2])
    warm = math.max(warm, now + ttl)
  elseif not last or now - last > max_gap then
    warm = math.max(warm, now + ttl)
  end
  redis.call('SET', KEYS[3], now)
  redis.call('SET', KEYS[4], warm)
  redis.call('SET', KEYS[5], run)
  return now, epoch, warm
end

local function expire(leases, records, now)
  local dead = redis.call('ZRANGEBYSCORE', leases, '-inf', now)
  for _, id in ipairs(dead) do
    redis.call('ZREM', leases, id)
    redis.call('HDEL', records, id)
  end
  if #dead > 0 then redis.call('INCR', KEYS[2]) end
  return #dead
end

-- The owner index counts one identity's live leases. Its key must live as long
-- as the latest of them, which need not be the lease written last: the TTL can
-- differ between registry replicas or change on restart.
local function sync_owner(owners, now)
  redis.call('ZREMRANGEBYSCORE', owners, '-inf', now)
  local latest = redis.call('ZRANGE', owners, -1, -1, 'WITHSCORES')
  if latest[2] then redis.call('PEXPIREAT', owners, latest[2]) end
end
`

// KEYS: 6 services, 7 leases, 8 records, 9 instance index, 10 owner leases.
// ARGV: 4 service, 5 id, 6 owner, 7 lease ID, 8 fingerprint, 9 metadata, 10 limit.
const registerBody = `
local limit = tonumber(ARGV[10])
if not present(4, 9) or not limit or limit <= 0 then return {'invalid'} end
local now = ensure()
expire(KEYS[7], KEYS[8], now)

local other = redis.call('GET', KEYS[9])
if other and other ~= ARGV[4] then return {'conflict'} end

local expires = now + ttl
local created = 0
local record
local raw = redis.call('HGET', KEYS[8], ARGV[5])
if raw then
  record = cjson.decode(raw)
  if record.owner ~= ARGV[6] then return {'forbidden'} end
  if record.fingerprint ~= ARGV[8] then return {'conflict'} end
else
  redis.call('ZREMRANGEBYSCORE', KEYS[10], '-inf', now)
  if redis.call('ZCARD', KEYS[10]) >= limit then return {'limit'} end
  record = {owner = ARGV[6], lease = ARGV[7], fingerprint = ARGV[8], meta = ARGV[9],
            status = 'ready', registered = now}
  created = 1
  redis.call('INCR', KEYS[2])
end
record.heartbeat = now
record.expires = expires
redis.call('HSET', KEYS[8], ARGV[5], cjson.encode(record))
redis.call('ZADD', KEYS[7], expires, ARGV[5])
redis.call('SET', KEYS[9], ARGV[4], 'PXAT', expires)
redis.call('ZADD', KEYS[10], expires, ARGV[5])
sync_owner(KEYS[10], now)
redis.call('SADD', KEYS[6], ARGV[4])
return {'ok', record.lease, expires, created}
`

// KEYS: 6 leases, 7 records, 8 instance index, 9 owner leases.
// ARGV: 4 id, 5 owner, 6 lease ID, 7 status, 8 service.
const heartbeatBody = `
if not present(4, 8) or (ARGV[7] ~= 'ready' and ARGV[7] ~= 'draining') then return {'invalid'} end
local now = ensure()
expire(KEYS[6], KEYS[7], now)

local raw = redis.call('HGET', KEYS[7], ARGV[4])
if not raw then return {'lost'} end
local record = cjson.decode(raw)
if record.owner ~= ARGV[5] then return {'forbidden'} end
if record.lease ~= ARGV[6] then return {'lost'} end
if record.status == 'draining' and ARGV[7] == 'ready' then return {'conflict'} end
if record.status ~= ARGV[7] then redis.call('INCR', KEYS[2]) end

local expires = now + ttl
record.status = ARGV[7]
record.heartbeat = now
record.expires = expires
redis.call('HSET', KEYS[7], ARGV[4], cjson.encode(record))
redis.call('ZADD', KEYS[6], expires, ARGV[4])
redis.call('SET', KEYS[8], ARGV[8], 'PXAT', expires)
redis.call('ZADD', KEYS[9], expires, ARGV[4])
sync_owner(KEYS[9], now)
return {'ok', expires}
`

// KEYS: 6 leases, 7 records, 8 instance index, 9 owner leases.
// ARGV: 4 id, 5 owner, 6 lease ID.
const deregisterBody = `
if not present(4, 6) then return {'invalid'} end
local now = ensure()
expire(KEYS[6], KEYS[7], now)

local raw = redis.call('HGET', KEYS[7], ARGV[4])
if not raw then return {'ok'} end
local record = cjson.decode(raw)
if record.owner ~= ARGV[5] then return {'forbidden'} end
if record.lease ~= ARGV[6] then return {'lost'} end

redis.call('HDEL', KEYS[7], ARGV[4])
redis.call('ZREM', KEYS[6], ARGV[4])
redis.call('DEL', KEYS[8])
redis.call('ZREM', KEYS[9], ARGV[4])
sync_owner(KEYS[9], now)
redis.call('INCR', KEYS[2])
return {'ok'}
`

// KEYS: 6 leases, 7 records. Expiring inside the read keeps one (epoch,
// revision) pair tied to one set of instances.
const listBody = `
local now, epoch, warm = ensure()
expire(KEYS[6], KEYS[7], now)
if warm > now then return {'warming', warm - now} end

local out = {'ok', epoch, redis.call('GET', KEYS[2])}
for _, id in ipairs(redis.call('ZRANGE', KEYS[6], 0, -1)) do
  local raw = redis.call('HGET', KEYS[7], id)
  if raw then out[#out + 1] = raw end
end
return out
`

const tickBody = `
local now, _, warm = ensure()
return {'ok', math.max(warm - now, 0)}
`

// KEYS: 6 leases, 7 records.
const sweepBody = `
local now = ensure()
return {'ok', expire(KEYS[6], KEYS[7], now)}
`

var (
	registerScript   = valkey.NewLuaScript(prelude + registerBody)
	heartbeatScript  = valkey.NewLuaScript(prelude + heartbeatBody)
	deregisterScript = valkey.NewLuaScript(prelude + deregisterBody)
	listScript       = valkey.NewLuaScript(prelude + listBody)
	tickScript       = valkey.NewLuaScript(prelude + tickBody)
	sweepScript      = valkey.NewLuaScript(prelude + sweepBody)
)
