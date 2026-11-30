# frozen_string_literal: true

# Verify the gateway's signed calls. Ruby standard library only. Copy this into your backend.
#
#   verifier = SigVerify::Verifier.new({ "dev-1" => "dev-secret" })
#   caller = verifier.check(method, path_and_query, headers, body)   # raises SigVerify::Rejected
#   result, replayed = verifier.once(caller.key_id, caller.idempotency_key) { do_the_action }
require "openssl"

module SigVerify
  MAX_SKEW = 300 # seconds, both directions
  REQUIRED = %w[x-ag-key-id x-ag-timestamp x-ag-player x-ag-idempotency-key x-ag-signature].freeze

  # The request is not from the gateway. Answer 401 and say nothing more.
  class Rejected < StandardError; end

  # Who sent the call. The player is authenticated once check returns.
  Caller = Struct.new(:player, :key_id, :idempotency_key)

  def self.signed_string(ts, key_id, method, path, player, idem, body)
    ["v1", ts.to_s, key_id, method.upcase, path, player, idem, OpenSSL::Digest::SHA256.hexdigest(body)].join("\n")
  end

  def self.sign(secret, ts, key_id, method, path, player, idem, body)
    OpenSSL::HMAC.hexdigest("SHA256", secret, signed_string(ts, key_id, method, path, player, idem, body))
  end

  class Verifier
    # secrets: key id => secret. Keep two during a rotation. now: unix seconds.
    def initialize(secrets, now: -> { Time.now.to_i })
      @secrets = secrets.dup.freeze
      @now = now
      @lock = Mutex.new
      @results = {} # "key id/idempotency key" => [expires, Entry]
    end

    # Checks one request. path is the path and query exactly as sent. Header names are matched
    # without case.
    def check(method, path, headers, body)
      h = headers.to_h { |k, v| [k.to_s.downcase, Array(v).first.to_s] }
      raise Rejected, "missing header" if REQUIRED.any? { |name| h.fetch(name, "").empty? }
      raise Rejected, "bad timestamp" unless h["x-ag-timestamp"].match?(/\A\d{1,18}\z/)

      ts = h["x-ag-timestamp"].to_i
      raise Rejected, "timestamp outside the allowed skew" if (@now.call - ts).abs > MAX_SKEW
      secret = @secrets[h["x-ag-key-id"]]
      raise Rejected, "unknown key" if secret.nil?
      want = SigVerify.sign(secret, ts, h["x-ag-key-id"], method, path, h["x-ag-player"], h["x-ag-idempotency-key"], body)
      # Constant time: == would leak how many leading characters matched.
      raise Rejected, "signature mismatch" unless OpenSSL.secure_compare(want, h["x-ag-signature"])

      Caller.new(h["x-ag-player"], h["x-ag-key-id"], h["x-ag-idempotency-key"])
    end

    Entry = Struct.new(:done, :value, :error, :cond)

    # Runs the block once per idempotency key and returns [value, replayed]. A repeat, even one
    # that arrives while the first is still running, gets the stored answer. Call it only after
    # check succeeded: the key is trusted only once it is signed.
    def once(key_id, idem)
      key = "#{key_id}/#{idem}"
      entry, first = @lock.synchronize do
        now = @now.call
        @results.delete_if { |_, (expires, e)| now > expires && e.done }
        hit = @results[key]
        if hit
          [hit[1], false]
        else
          e = Entry.new(false, nil, nil, ConditionVariable.new)
          @results[key] = [now + 2 * MAX_SKEW, e]
          [e, true]
        end
      end

      unless first
        @lock.synchronize { entry.cond.wait(@lock) until entry.done }
        raise entry.error if entry.error

        return [entry.value, true]
      end

      begin
        value = yield
      rescue StandardError => e
        @lock.synchronize do
          @results.delete(key) # it did not finish: let a retry run
          entry.error = e
          entry.done = true
          entry.cond.broadcast
        end
        raise
      end
      @lock.synchronize do
        entry.value = value
        entry.done = true
        entry.cond.broadcast
      end
      [value, false]
    end
  end
end
