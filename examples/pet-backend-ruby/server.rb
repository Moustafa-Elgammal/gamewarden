# frozen_string_literal: true

# A toy pet shop REST API that accepts the gateway's signed calls. WEBrick and the standard library.
#
# The same API as examples/pet-backend-python. It uses examples/signing/ruby/sigverify.rb to check
# the signature and to make a repeated idempotency key return the stored answer.
require "bundler/setup"
require "json"
require "webrick"
require_relative "sigverify"

SECRET = ENV.fetch("GAMEWARDEN_SIGNING_SECRET", "")
KEY_ID = ENV.fetch("KEY_ID", "dev-1") # the gateway's --key-id default
abort "set GAMEWARDEN_SIGNING_SECRET" if SECRET.empty?
MAX_BODY = 1 << 20

VERIFIER = SigVerify::Verifier.new({ KEY_ID => SECRET })
LOCK = Mutex.new
STATE = { coins: 100, pets: { "rex" => { "name" => "rex", "species" => "dog", "hunger" => 80 } } }

# An expected 4xx. The gateway shows the text to the agent: a code and a hint.
class Refuse < StandardError
  attr_reader :status, :text

  def initialize(status, text)
    super(text)
    @status = status
    @text = text
  end
end

def parse(body, *keys, hint)
  data = JSON.parse(body)
  raise Refuse.new(400, hint) unless data.is_a?(Hash) && keys.all? { |k| data.key?(k) }

  data.values_at(*keys)
rescue JSON::ParserError
  raise Refuse.new(400, hint)
end

def shop(_body, _name)
  [200, { "coins" => STATE[:coins], "pets" => STATE[:pets].keys }]
end

def get_pet(_body, name)
  pet = STATE[:pets][name]
  raise Refuse.new(404, "no_such_pet: you do not own that pet") if pet.nil?

  [200, pet]
end

def feed(body, _name)
  pet_name, food, amount = parse(body, "pet", "food", "amount", "bad_request: send pet, food and amount")
  begin
    amount = Integer(amount)
  rescue ArgumentError, TypeError
    raise Refuse.new(400, "bad_request: send pet, food and amount")
  end
  price = { "kibble" => 1, "fish" => 2 }[food]
  raise Refuse.new(400, "bad_request: food must be kibble or fish") if price.nil? || amount < 1

  pet = STATE[:pets][pet_name]
  raise Refuse.new(404, "no_such_pet: you do not own that pet") if pet.nil?

  cost = price * amount
  raise Refuse.new(422, "not_enough_coins: need #{cost}, have #{STATE[:coins]}") if STATE[:coins] < cost

  STATE[:coins] -= cost
  pet["hunger"] = [0, pet["hunger"] - 10 * amount].max
  [200, { "pet" => pet["name"], "hunger" => pet["hunger"], "coins" => STATE[:coins] }]
end

def adopt(body, _name)
  name, species = parse(body, "name", "species", "bad_request: send name and species")
  unless name.is_a?(String) && species.is_a?(String) && !name.empty? && !species.empty?
    raise Refuse.new(400, "bad_request: send name and species")
  end
  raise Refuse.new(409, "name_taken: pick another name") if STATE[:pets].key?(name)
  raise Refuse.new(422, "not_enough_coins: need 50, have #{STATE[:coins]}") if STATE[:coins] < 50

  STATE[:coins] -= 50
  STATE[:pets][name] = { "name" => name, "species" => species, "hunger" => 50 }
  [201, { "adopted" => name, "coins" => STATE[:coins] }]
end

ROUTES = {
  %w[GET /api/v1/shop] => method(:shop),
  %w[POST /api/v1/pets/feed] => method(:feed),
  %w[POST /api/v1/pets/adopt] => method(:adopt)
}.freeze

# Refusals are short plain text, results are JSON.
def send_answer(res, status, payload, replay = false)
  res.status = status
  if payload.is_a?(String)
    res["Content-Type"] = "text/plain; charset=utf-8"
    res.body = payload
  else
    res["Content-Type"] = "application/json"
    res.body = JSON.generate(payload)
  end
  res["X-Idempotent-Replay"] = "true" if replay
end

def serve(req, res)
  # WEBrick's req.path is decoded and normalized. The signature covers the request target exactly
  # as sent, query included, which is req.unparsed_uri. The body is the raw bytes.
  target = req.unparsed_uri
  # A GET has no Content-Length, and WEBrick's content_length raises on that.
  return send_answer(res, 401, "unauthorized") if req["content-length"].to_i > MAX_BODY

  body = (req.body || "").b
  begin
    # 1. signature and timestamp, over the path exactly as sent (query included)
    caller = VERIFIER.check(req.request_method, target, req.header, body)
  rescue SigVerify::Rejected
    return send_answer(res, 401, "unauthorized") # say nothing about why
  end

  path = target.split(/[?#]/, 2).first
  name = nil
  handler = ROUTES[[req.request_method, path]]
  if handler.nil? && req.request_method == "GET" && path.start_with?("/api/v1/pets/")
    handler = method(:get_pet)
    name = path.rpartition("/").last
  end
  return send_answer(res, 404, "not_found") if handler.nil?

  # 2. run the action once per idempotency key; a repeat gets the stored answer
  (status, payload), replayed = VERIFIER.once(caller.key_id, caller.idempotency_key) do
    LOCK.synchronize do
      handler.call(body, name)
    rescue Refuse => e
      [e.status, e.text]
    end
  end
  send_answer(res, status, payload, replayed)
end

host, _, port = ENV.fetch("BACKEND_ADDR", "127.0.0.1:9090").rpartition(":")
server = WEBrick::HTTPServer.new(
  BindAddress: host, Port: Integer(port),
  Logger: WEBrick::Log.new($stderr, WEBrick::Log::WARN),
  AccessLog: [[$stderr, "pet shop: %h \"%r\" %s"]]
)
server.mount_proc("/") { |req, res| serve(req, res) }
%w[INT TERM].each { |sig| trap(sig) { server.shutdown } }
$stdout.sync = true
puts "pet shop listening on #{host} #{port}"
server.start
