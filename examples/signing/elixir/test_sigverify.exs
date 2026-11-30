# Tests with ExUnit, which ships with Elixir:  elixir test_sigverify.exs
ExUnit.start(trace: true)
Code.require_file("sigverify.ex", __DIR__)

defmodule SigVerifyTest do
  use ExUnit.Case

  # JSON is in the standard library since Elixir 1.18.
  @v JSON.decode!(File.read!(Path.join(__DIR__, "../vector.json")))
  @ts @v["timestamp"]

  defp headers(over \\ %{}) do
    Map.merge(
      %{
        "X-AG-Key-Id" => @v["key_id"],
        "X-AG-Timestamp" => to_string(@ts),
        "X-AG-Player" => @v["player"],
        "X-AG-Idempotency-Key" => @v["idempotency_key"],
        "X-AG-Signature" => @v["signature"]
      },
      over
    )
  end

  defp verifier(now \\ @ts),
    do: SigVerify.new(%{@v["key_id"] => @v["secret"]}, now: fn -> now end)

  test "matches the published vector" do
    args = [
      @ts,
      @v["key_id"],
      @v["method"],
      @v["path"],
      @v["player"],
      @v["idempotency_key"],
      @v["body"]
    ]

    assert apply(SigVerify, :signed_string, args) == @v["signed_string"]
    assert apply(SigVerify, :sign, [@v["secret"] | args]) == @v["signature"]
  end

  test "accepts the vector" do
    assert {:ok, caller} =
             SigVerify.check(verifier(), @v["method"], @v["path"], headers(), @v["body"])

    assert caller.player == "player-7"
  end

  test "header names match without case" do
    lower = for {k, val} <- headers(), do: {String.downcase(k), val}

    assert {:ok, caller} =
             SigVerify.check(verifier(), @v["method"], @v["path"], lower, @v["body"])

    assert caller.player == "player-7"
  end

  for {name, over, body, path, now} <- [
        {"tampered signature", %{"X-AG-Signature" => String.duplicate("0", 64)}, nil, nil, 0},
        {"short signature", %{"X-AG-Signature" => "abcd"}, nil, nil, 0},
        {"tampered player", %{"X-AG-Player" => "mallory"}, nil, nil, 0},
        {"tampered body", %{}, :tampered, nil, 0},
        {"tampered path", %{}, nil, "/api/v1/pets/feed?src=other", 0},
        {"unknown key", %{"X-AG-Key-Id" => "nope"}, nil, nil, 0},
        {"missing header", %{"X-AG-Idempotency-Key" => ""}, nil, nil, 0},
        {"bad timestamp", %{"X-AG-Timestamp" => "soon"}, nil, nil, 0},
        {"six minutes late", %{}, nil, nil, 360},
        {"six minutes early", %{}, nil, nil, -360}
      ] do
    @over over
    @body body
    @path path
    @now now
    test "rejects #{name}" do
      body =
        if @body == :tampered,
          do: String.replace(@v["body"], "2", "9", global: false),
          else: @v["body"]

      path = @path || @v["path"]

      assert {:error, _} =
               SigVerify.check(verifier(@ts + @now), @v["method"], path, headers(@over), body)
    end
  end

  test "a replayed idempotency key returns the stored result" do
    v = verifier()
    counter = :counters.new(1, [])

    run = fn ->
      :counters.add(counter, 1, 1)
      %{"run" => :counters.get(counter, 1)}
    end

    assert SigVerify.once(v, @v["key_id"], @v["idempotency_key"], run) == {%{"run" => 1}, false}
    assert SigVerify.once(v, @v["key_id"], @v["idempotency_key"], run) == {%{"run" => 1}, true}
    assert :counters.get(counter, 1) == 1
  end

  test "a concurrent repeat waits for the first answer" do
    v = verifier()
    me = self()

    first =
      Task.async(fn ->
        SigVerify.once(v, "k", "slow", fn ->
          send(me, :started)

          receive do
            :release -> "done"
          end
        end)
      end)

    assert_receive :started
    second = Task.async(fn -> SigVerify.once(v, "k", "slow", fn -> "ran twice" end) end)
    Process.sleep(50)
    send(first.pid, :release)
    assert Task.await(first) == {"done", false}
    assert Task.await(second) == {"done", true}
  end

  test "a failed action can be retried" do
    v = verifier()

    assert_raise RuntimeError, fn ->
      SigVerify.once(v, "k", "i1", fn -> raise "backend down" end)
    end

    assert SigVerify.once(v, "k", "i1", fn -> "ok" end) == {"ok", false}
  end
end
