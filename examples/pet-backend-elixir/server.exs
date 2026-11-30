# A toy pet shop REST API that accepts the gateway's signed calls. Elixir and Erlang/OTP only.
#
# The same API as examples/pet-backend-python. OTP's built-in web server (:httpd from inets)
# hands each request to PetShop.do/1 with the request line's path exactly as sent and the body
# as raw bytes. examples/signing/elixir/sigverify.ex checks the signature, and its once helper
# makes a repeated idempotency key return the stored answer.
#
#   GAMEWARDEN_SIGNING_SECRET=dev-secret BACKEND_ADDR=127.0.0.1:9090 elixir server.exs
Code.require_file("sigverify.ex", __DIR__)

defmodule PetShop.Refuse do
  # An expected 4xx. The gateway shows the text to the agent: a code and a hint.
  defexception [:status, :text]

  @impl true
  def message(%{text: text}), do: text
end

defmodule PetShop.Shop do
  # The shop's rules. Each action takes the state and returns {{status, payload}, new state};
  # PetShop runs it inside an Agent, one at a time.
  alias PetShop.Refuse

  def initial, do: %{coins: 100, pets: %{"rex" => %{name: "rex", species: "dog", hunger: 80}}}

  def shop(s, _body, _name), do: {{200, %{coins: s.coins, pets: Map.keys(s.pets)}}, s}

  def get_pet(s, _body, name) do
    case s.pets[name] do
      nil -> raise Refuse, status: 404, text: "no_such_pet: you do not own that pet"
      pet -> {{200, pet}, s}
    end
  end

  def feed(s, body, _name) do
    {pet_name, food, amount} =
      with {:ok, %{"pet" => p, "food" => f, "amount" => a}} <- decode(body),
           {:ok, n} <- integer(a) do
        {p, f, n}
      else
        _ -> raise Refuse, status: 400, text: "bad_request: send pet, food and amount"
      end

    price = %{"kibble" => 1, "fish" => 2}[food]

    if price == nil or amount < 1,
      do: raise(Refuse, status: 400, text: "bad_request: food must be kibble or fish")

    pet = s.pets[pet_name] || raise(Refuse, status: 404, text: "no_such_pet: you do not own that pet")
    cost = price * amount

    if s.coins < cost,
      do: raise(Refuse, status: 422, text: "not_enough_coins: need #{cost}, have #{s.coins}")

    pet = %{pet | hunger: max(0, pet.hunger - 10 * amount)}
    s = %{s | coins: s.coins - cost, pets: Map.put(s.pets, pet_name, pet)}
    {{200, %{pet: pet.name, hunger: pet.hunger, coins: s.coins}}, s}
  end

  def adopt(s, body, _name) do
    {name, species} =
      case decode(body) do
        {:ok, %{"name" => n, "species" => sp}} when is_binary(n) and n != "" and is_binary(sp) and sp != "" ->
          {n, sp}

        _ ->
          raise Refuse, status: 400, text: "bad_request: send name and species"
      end

    if Map.has_key?(s.pets, name), do: raise(Refuse, status: 409, text: "name_taken: pick another name")

    if s.coins < 50,
      do: raise(Refuse, status: 422, text: "not_enough_coins: need 50, have #{s.coins}")

    pets = Map.put(s.pets, name, %{name: name, species: species, hunger: 50})
    s = %{s | coins: s.coins - 50, pets: pets}
    {{201, %{adopted: name, coins: s.coins}}, s}
  end

  defp decode(body) do
    case JSON.decode(body) do
      {:ok, %{} = data} -> {:ok, data}
      _ -> :error
    end
  end

  # Like Python's int(): whole numbers, floats cut toward zero, and digit strings.
  defp integer(a) when is_integer(a), do: {:ok, a}
  defp integer(a) when is_float(a), do: {:ok, trunc(a)}

  defp integer(a) when is_binary(a) do
    case Integer.parse(String.trim(a)) do
      {n, ""} -> {:ok, n}
      _ -> :error
    end
  end

  defp integer(_), do: :error
end

defmodule PetShop do
  # The :httpd callback module. :httpd calls do/1 in the connection's process for each request.
  require Record
  Record.defrecord(:mod, Record.extract(:mod, from_lib: "inets/include/httpd.hrl"))

  alias PetShop.{Refuse, Shop}

  @routes %{
    {"GET", "/api/v1/shop"} => :shop,
    {"POST", "/api/v1/pets/feed"} => :feed,
    {"POST", "/api/v1/pets/adopt"} => :adopt
  }

  # do is a reserved word in Elixir, so the name is unquoted.
  def unquote(:do)(m) do
    method = to_string(mod(m, :method))
    raw_path = to_string(mod(m, :request_uri))
    headers = for {k, v} <- mod(m, :parsed_header), do: {to_string(k), to_string(v)}
    body = :erlang.list_to_binary(mod(m, :entity_body))
    verifier = :persistent_term.get({__MODULE__, :verifier})

    {status, payload, replayed} =
      # 1. signature and timestamp, over the path exactly as sent (query included)
      case SigVerify.check(verifier, method, raw_path, headers, body) do
        {:error, _} ->
          {401, "unauthorized", false} # say nothing about why

        {:ok, caller} ->
          case route(method, raw_path) do
            nil ->
              {404, "not_found", false}

            {action, name} ->
              # 2. run the action once per idempotency key; a repeat gets the stored answer
              {{status, payload}, replayed} =
                SigVerify.once(verifier, caller.key_id, caller.idempotency_key, fn ->
                  run(action, body, name)
                end)

              {status, payload, replayed}
          end
      end

    {:proceed, [{:response, {:response, head(status, payload, replayed), encode(payload)}}]}
  end

  defp route(method, raw_path) do
    path = raw_path |> String.split("?", parts: 2) |> hd()

    case @routes[{method, path}] do
      nil ->
        if method == "GET" and String.starts_with?(path, "/api/v1/pets/"),
          do: {:get_pet, path |> String.split("/") |> List.last()}

      action ->
        {action, nil}
    end
  end

  defp run(action, body, name) do
    Agent.get_and_update(PetShop.State, fn s ->
      try do
        apply(Shop, action, [s, body, name])
      rescue
        r in Refuse -> {{r.status, r.text}, s}
      end
    end)
  end

  # Refusals are short plain text, results are JSON.
  defp encode(payload) when is_binary(payload), do: payload
  defp encode(payload), do: JSON.encode!(payload)

  defp head(status, payload, replayed) do
    type = if is_binary(payload), do: ~c"text/plain; charset=utf-8", else: ~c"application/json"
    size = payload |> encode() |> byte_size() |> Integer.to_charlist()
    head = [code: status, content_type: type, content_length: size]
    if replayed, do: head ++ [{~c"x-idempotent-replay", ~c"true"}], else: head
  end

  def main do
    secret = System.get_env("GAMEWARDEN_SIGNING_SECRET", "")
    key_id = System.get_env("KEY_ID", "dev-1") # the gateway's --key-id default
    if secret == "", do: raise("set GAMEWARDEN_SIGNING_SECRET")

    {:ok, _} = Agent.start_link(&Shop.initial/0, name: PetShop.State)
    :persistent_term.put({__MODULE__, :verifier}, SigVerify.new(%{key_id => secret}))

    [host, port] =
      System.get_env("BACKEND_ADDR", "127.0.0.1:9090") |> String.split(~r/:(?=[^:]*$)/)

    {:ok, ip} = :inet.parse_address(to_charlist(host))
    {:ok, _} = Application.ensure_all_started(:inets)

    {:ok, _} =
      :inets.start(:httpd,
        port: String.to_integer(port),
        bind_address: ip,
        server_name: ~c"pet-shop",
        server_root: ~c"/tmp",
        document_root: ~c"/tmp",
        modules: [__MODULE__],
        max_body_size: 1_048_576
      )

    IO.puts("pet shop listening on #{host} #{port}")
    Process.sleep(:infinity)
  end
end

PetShop.main()
