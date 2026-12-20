using System;
using System.Collections.Generic;
using System.Diagnostics;
using BoomSquad;

// C# 客户端联机的冒烟：登录、排队、和补位的 bot 在 battled 里把一局打完，每个回合边界自报哈希并和
// 服务端那份比。hosts/matchd 的 `TestCSharpClientPlaysAMatchOnBattled` 用 csc 把它编出来跑。
//
// 退出码同 roomcli：0 全绿；1 这个客户端自己的某条断言不成立；2 没跑起来，或者握手级拒绝。
//
// 用法：NetBridgeSmoke -gate http://127.0.0.1:7900 -match http://127.0.0.1:7950 -name alice [-frame-ms 16] [-rejoin-at T]
//
// `-frame-ms` 是 Unity 主循环的缩影：每"帧"调一次 `RoomClient.Pump`（收帧在后台线程上），两帧之间等这么久。
// 默认 16（60 FPS）。超过 10 秒一条服务端消息都没处理到就红 —— 一条死掉的连接不能等到测试超时。
//
// `-rejoin-at T`：本地 tick 走到 T 的那一帧把连接掐掉，带着 have_tick=T 重新握手，把服务端的快照装回去
// 接着打（`RoomClient.Reconnect`）。服务端在这期间继续 step —— 重连拿到的不是一份暂停的世界。
internal static class NetBridgeSmoke
{
    static int Main(string[] args)
    {
        string gate = null, match = null, name = null;
        int frameMs = 16;
        uint rejoinAt = 0;
        for (int i = 0; i + 1 < args.Length; i += 2)
        {
            switch (args[i])
            {
                case "-gate": gate = args[i + 1]; break;
                case "-match": match = args[i + 1]; break;
                case "-name": name = args[i + 1]; break;
                case "-rejoin-at":
                    if (!uint.TryParse(args[i + 1], out rejoinAt))
                    {
                        Console.Error.WriteLine("netsmoke: -rejoin-at wants a tick number, got \"" + args[i + 1] + "\"");
                        return 2;
                    }
                    break;
                case "-frame-ms":
                    if (!int.TryParse(args[i + 1], out frameMs) || frameMs < 0)
                    {
                        Console.Error.WriteLine("netsmoke: -frame-ms wants a number of milliseconds, got \"" + args[i + 1] + "\"");
                        return 2;
                    }
                    break;
                default:
                    Console.Error.WriteLine("netsmoke: unknown flag " + args[i]);
                    return 2;
            }
        }
        if (gate == null || match == null || name == null)
        {
            Console.Error.WriteLine("usage: NetBridgeSmoke -gate http://host:port -match http://host:port -name NAME [-frame-ms 16] [-rejoin-at T]");
            return 2;
        }

        RoomClient room = null;
        try
        {
            var client = new GateClient(gate, match);
            SignIn who = client.SignIn(name);
            Console.WriteLine("client   signed in as \"{0}\": player {1}", name, who.Player);
            QueuedSeat seat = client.Queue(who.Session);
            Console.WriteLine("client   queued as player {0}: room {1} seat {2} at {3}", who.Player, seat.Room, seat.Seat, seat.Addr);

            room = new RoomClient(seat.Room, seat.Seat, seat.Ticket, Console.Error.WriteLine);
            room.Connect(seat.Addr);

            // 剧本：golden 那局里属于这个席位（slot = 席位 = 队伍）的输入，按 tick 排好。
            List<SimInput> script = new List<SimInput>();
            foreach (SimInput f in room.Match.GoldenScript())
                if (f.Slot == seat.Seat)
                    script.Add(f);
            script.Sort((a, b) => a.Tick.CompareTo(b.Tick));
            if (script.Count == 0)
                throw new WireException("sim_golden_script has no input for seat " + seat.Seat);
            Console.Error.WriteLine("script   {0} input(s) for seat {1}", script.Count, seat.Seat);

            room.Ready(script);

            // Unity 主循环的缩影：收帧在后台线程上（`StartReceiving`），每帧 `Pump` 一次 —— 排空收到的、
            // step 到许可、把到期的意图发出去。主线程从不在 Recv 上阻塞。
            room.StartReceiving();
            Stopwatch clock = Stopwatch.StartNew();
            TimeSpan lastFrame = TimeSpan.Zero;
            while (!room.Done)
            {
                if (room.Pump(script) > 0)
                    lastFrame = clock.Elapsed;
                else if (clock.Elapsed - lastFrame > TimeSpan.FromSeconds(10))
                {
                    Console.WriteLine("client   FAIL  no server frame for 10 s at tick " + room.Tick +
                        " — the connection is dead or the room is stuck");
                    return 1;
                }
                if (rejoinAt > 0 && room.Tick >= rejoinAt)
                {
                    // 掉线、重连、装快照都压在 这一帧里（和 roomcli 的 rejoin 一样是同步的）。
                    room.Reconnect(room.Tick);
                    rejoinAt = 0;
                    lastFrame = clock.Elapsed;
                }
                System.Threading.Thread.Sleep(frameMs);
            }

            ulong hash = room.Match.StateHash();
            Console.WriteLine("client   seat={0} tick={1} hash={2} winner={3} turns={4} rejects={5}",
                seat.Seat, room.Tick, "0x" + hash.ToString("x16"), room.ByeWinner, room.ComparedTurns, room.Rejects.Count);

            // 服务端报过的每一个回合边界都必须被比过。少比一个的那天，一次分叉会因为"客户端没跑到
            // 那里"而无声无息。
            if (room.ComparedTurns != room.ServerTurns)
                room.Fails.Add("the server reported " + room.ServerTurns + " turn boundaries but only " + room.ComparedTurns + " were compared");
            if (room.ComparedTurns == 0)
                room.Fails.Add("not a single turn boundary was compared — a match with no turn change has a perfectly stable hash");
            if (room.IntentsSent != script.Count)
                room.Fails.Add("only " + room.IntentsSent + " of " + script.Count + " script inputs were sent");
            // 一个行为正确的客户端**从来不会**收到 Reject。
            foreach (string r in room.Rejects)
                room.Fails.Add("the server rejected a message: " + r);

            if (room.Fails.Count > 0)
            {
                foreach (string f in room.Fails)
                    Console.WriteLine("client   FAIL  " + f);
                return 1;
            }
            Console.WriteLine("client   seat {0}  {1} turns  OK  ({2:F1}s)", seat.Seat, room.ComparedTurns, clock.Elapsed.TotalSeconds);
            return 0;
        }
        catch (RoomRefusedException e)
        {
            Console.WriteLine("client   Reject {0}  (handshake refused)", Wire.Name(e.Reason));
            return 2;
        }
        catch (GateRefusedException e)
        {
            Console.WriteLine("client   refused: " + e.Message);
            return 2;
        }
        catch (Exception e)
        {
            Console.Error.WriteLine("netsmoke: " + e.Message);
            return 2;
        }
        finally
        {
            if (room != null)
                room.Dispose();
        }
    }
}
