package redis

// casScript atomically replaces a bucket state when it still matches the
// expected value. Empty expected means "the key must be absent".
//
// KEYS[1] bucket key
// ARGV[1] expected JSON ("" = absent)
// ARGV[2] next JSON
// ARGV[3] ttl milliseconds (0 = no expiry)
//
// Returns 1 when the swap happened, 0 otherwise.
const casScript = `
local current = redis.call('GET', KEYS[1])
if ARGV[1] == '' then
  if current then return 0 end
elseif current ~= ARGV[1] then
  return 0
end
redis.call('SET', KEYS[1], ARGV[2])
local ttl = tonumber(ARGV[3])
if ttl and ttl > 0 then
  redis.call('PEXPIRE', KEYS[1], ttl)
end
return 1
`
