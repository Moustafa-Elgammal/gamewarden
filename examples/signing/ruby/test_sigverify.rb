# frozen_string_literal: true

# Tests with minitest, which ships with Ruby:  ruby test_sigverify.rb
require "json"
require "minitest/autorun"
require_relative "sigverify"

V = JSON.parse(File.read(File.join(__dir__, "..", "vector.json")))
TS = V["timestamp"]

class SigVerifyTest < Minitest::Test
  def headers(over = {})
    {
      "X-AG-Key-Id" => V["key_id"], "X-AG-Timestamp" => TS.to_s, "X-AG-Player" => V["player"],
      "X-AG-Idempotency-Key" => V["idempotency_key"], "X-AG-Signature" => V["signature"],
    }.merge(over)
  end

  def verifier(now = TS)
    SigVerify::Verifier.new({ V["key_id"] => V["secret"] }, now: -> { now })
  end

  def test_matches_the_published_vector
    args = [TS, V["key_id"], V["method"], V["path"], V["player"], V["idempotency_key"], V["body"]]
    assert_equal V["signed_string"], SigVerify.signed_string(*args)
    assert_equal V["signature"], SigVerify.sign(V["secret"], *args)
  end

  def test_accepts_the_vector
    assert_equal "player-7", verifier.check(V["method"], V["path"], headers, V["body"]).player
  end

  def test_header_names_match_without_case
    lower = headers.transform_keys(&:downcase)
    assert_equal "player-7", verifier.check(V["method"], V["path"], lower, V["body"]).player
  end

  CASES = {
    "tampered signature" => [{ "X-AG-Signature" => "0" * 64 }, V["body"], V["path"], TS],
    "short signature" => [{ "X-AG-Signature" => "abcd" }, V["body"], V["path"], TS],
    "tampered player" => [{ "X-AG-Player" => "mallory" }, V["body"], V["path"], TS],
    "tampered body" => [{}, V["body"].sub("2", "9"), V["path"], TS],
    "tampered path" => [{}, V["body"], "/api/v1/pets/feed?src=other", TS],
    "unknown key" => [{ "X-AG-Key-Id" => "nope" }, V["body"], V["path"], TS],
    "missing header" => [{ "X-AG-Idempotency-Key" => "" }, V["body"], V["path"], TS],
    "bad timestamp" => [{ "X-AG-Timestamp" => "soon" }, V["body"], V["path"], TS],
    "six minutes late" => [{}, V["body"], V["path"], TS + 360],
    "six minutes early" => [{}, V["body"], V["path"], TS - 360],
  }.freeze

  CASES.each do |name, (over, body, path, now)|
    define_method("test_rejects_#{name.tr(' ', '_')}") do
      assert_raises(SigVerify::Rejected) { verifier(now).check(V["method"], path, headers(over), body) }
    end
  end

  def test_a_replayed_idempotency_key_returns_the_stored_result
    v = verifier
    calls = 0
    first = v.once(V["key_id"], V["idempotency_key"]) { { "run" => calls += 1 } }
    second = v.once(V["key_id"], V["idempotency_key"]) { { "run" => calls += 1 } }
    assert_equal [{ "run" => 1 }, false], first
    assert_equal [{ "run" => 1 }, true], second
    assert_equal 1, calls
  end

  def test_a_concurrent_repeat_waits_for_the_first_answer
    v = verifier
    started = Queue.new
    release = Queue.new
    first = Thread.new { v.once("k", "slow") { started << true; release.pop; "done" } }
    started.pop
    second = Thread.new { v.once("k", "slow") { "ran twice" } }
    sleep 0.05
    release << true
    assert_equal ["done", false], first.value
    assert_equal ["done", true], second.value
  end

  def test_a_failed_action_can_be_retried
    v = verifier
    assert_raises(RuntimeError) { v.once("k", "i1") { raise "backend down" } }
    assert_equal ["ok", false], v.once("k", "i1") { "ok" }
  end
end
