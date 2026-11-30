# Verify the gateway's signed calls. Elixir and Erlang/OTP only. Copy this into your backend.
#
#   v = SigVerify.new(%{"dev-1" => "dev-secret"})
#   {:ok, caller} = SigVerify.check(v, method, path_and_query, headers, body)  # or {:error, reason}
#   {value, replayed?} = SigVerify.once(v, caller.key_id, caller.idempotency_key, fn -> act() end)
defmodule SigVerify do
  use GenServer

  @max_skew 300
  @required ~w(x-ag-key-id x-ag-timestamp x-ag-player x-ag-idempotency-key x-ag-signature)

  defstruct [:secrets, :now, :store]

  defmodule Caller do
    # Who sent the call. The player is authenticated once check returns {:ok, caller}.
    defstruct [:player, :key_id, :idempotency_key]
  end

  def signed_string(ts, key_id, method, path, player, idem, body) do
    body_hash = Base.encode16(:crypto.hash(:sha256, body), case: :lower)
    parts = ["v1", to_string(ts), key_id, String.upcase(method), path, player, idem, body_hash]
    Enum.join(parts, "\n")
  end

  def sign(secret, ts, key_id, method, path, player, idem, body) do
    string = signed_string(ts, key_id, method, path, player, idem, body)
    Base.encode16(:crypto.mac(:hmac, :sha256, secret, string), case: :lower)
  end

  # secrets: key id => secret. Keep two during a rotation. now: a function returning unix seconds.
  # The idempotency store is a process linked to the caller; in an app, start it once at boot.
  def new(secrets, opts \\ []) do
    now = Keyword.get(opts, :now, fn -> System.os_time(:second) end)
    {:ok, store} = GenServer.start_link(__MODULE__, now)
    %SigVerify{secrets: Map.new(secrets), now: now, store: store}
  end

  # Checks one request. path is the path and query exactly as sent. headers is a map or a list of
  # {name, value} pairs (Plug's req_headers works); names are matched without case.
  # On {:error, reason}, answer 401 and say nothing more.
  def check(%SigVerify{} = v, method, path, headers, body) do
    h =
      Enum.reduce(headers, %{}, fn {k, val}, acc ->
        Map.put_new(acc, String.downcase(to_string(k)), one(val))
      end)

    cond do
      Enum.any?(@required, &(Map.get(h, &1, "") == "")) ->
        {:error, "missing header"}

      not Regex.match?(~r/\A\d{1,18}\z/, h["x-ag-timestamp"]) ->
        {:error, "bad timestamp"}

      abs(v.now.() - String.to_integer(h["x-ag-timestamp"])) > @max_skew ->
        {:error, "timestamp outside the allowed skew"}

      not Map.has_key?(v.secrets, h["x-ag-key-id"]) ->
        {:error, "unknown key"}

      not signature_ok?(v.secrets[h["x-ag-key-id"]], method, path, h, body) ->
        {:error, "signature mismatch"}

      true ->
        {:ok, caller(h)}
    end
  end

  defp signature_ok?(secret, method, path, h, body) do
    %{"x-ag-key-id" => key_id, "x-ag-player" => player, "x-ag-idempotency-key" => idem} = h
    ts = String.to_integer(h["x-ag-timestamp"])
    want = sign(secret, ts, key_id, method, path, player, idem, body)
    got = h["x-ag-signature"]
    # Constant time: == would leak how many leading characters matched.
    # :crypto.hash_equals/2 raises on unequal sizes, so compare the sizes first.
    byte_size(want) == byte_size(got) and :crypto.hash_equals(want, got)
  end

  defp caller(h) do
    %Caller{
      player: h["x-ag-player"],
      key_id: h["x-ag-key-id"],
      idempotency_key: h["x-ag-idempotency-key"]
    }
  end

  defp one([first | _]), do: to_string(first)
  defp one([]), do: ""
  defp one(val), do: to_string(val)

  # Runs fun once per idempotency key and returns {value, replayed?}. A repeat, even one that
  # arrives while the first is still running, gets the stored answer. Call it only after check
  # succeeded: the key is trusted only once it is signed.
  def once(%SigVerify{store: store}, key_id, idem, fun) do
    key = {key_id, idem}

    case GenServer.call(store, {:claim, key}, :infinity) do
      {:done, value} ->
        {value, true}

      {:failed, {kind, reason, stack}} ->
        :erlang.raise(kind, reason, stack)

      :run ->
        try do
          fun.()
        catch
          kind, reason ->
            # It did not finish: let a retry run.
            GenServer.call(store, {:fail, key, {kind, reason, __STACKTRACE__}})
            :erlang.raise(kind, reason, __STACKTRACE__)
        else
          value ->
            GenServer.call(store, {:finish, key, value})
            {value, false}
        end
    end
  end

  # The store: key => {:running, monitor, waiters} | {:done, expires, value}.

  @impl true
  def init(now), do: {:ok, %{now: now, results: %{}}}

  @impl true
  def handle_call({:claim, key}, {pid, _} = from, s) do
    now = s.now.()

    results =
      Map.reject(s.results, fn {_, e} -> match?({:done, expires, _} when now > expires, e) end)

    case results[key] do
      nil ->
        ref = Process.monitor(pid)
        {:reply, :run, %{s | results: Map.put(results, key, {:running, ref, []})}}

      {:done, _, value} ->
        {:reply, {:done, value}, %{s | results: results}}

      {:running, ref, waiters} ->
        {:noreply, %{s | results: Map.put(results, key, {:running, ref, [from | waiters]})}}
    end
  end

  def handle_call({:finish, key, value}, _from, s) do
    {:running, ref, waiters} = s.results[key]
    Process.demonitor(ref, [:flush])
    Enum.each(waiters, &GenServer.reply(&1, {:done, value}))

    {:reply, :ok,
     %{s | results: Map.put(s.results, key, {:done, s.now.() + 2 * @max_skew, value})}}
  end

  def handle_call({:fail, key, failure}, _from, s) do
    {:running, ref, waiters} = s.results[key]
    Process.demonitor(ref, [:flush])
    {:reply, :ok, fail(s, key, waiters, failure)}
  end

  # The process running the action died: drop its entry so a retry can run.
  @impl true
  def handle_info({:DOWN, ref, :process, _, reason}, s) do
    case Enum.find(s.results, fn {_, e} -> match?({:running, ^ref, _}, e) end) do
      {key, {:running, _, waiters}} -> {:noreply, fail(s, key, waiters, {:exit, reason, []})}
      nil -> {:noreply, s}
    end
  end

  defp fail(s, key, waiters, failure) do
    Enum.each(waiters, &GenServer.reply(&1, {:failed, failure}))
    %{s | results: Map.delete(s.results, key)}
  end
end
