using System;
using System.Collections.Generic;
using System.Diagnostics;
using BoomSquad;

// C# 客户端联机的冒烟：登录、排队、和补位的 bot 在 battled 里把一局打完，每个回合边界自报哈希并和
// 服务端那份比。hosts/matchd 的 `TestCSharpClientPlaysAMatchOnBattled` 用 csc 把它编出来跑。
//
// 退出码同 roomcli：0 全绿；1 这个客户端自己的某条断言不成立；2 没跑起来，或者握手级拒绝。
//
// 用法：NetBridgeSmoke -gate http://127.0.0.1:7900 -match http://127.0.0.1:7950 -name alice
internal static class NetBridgeSmoke
{
    static int Main(string[] args)
    {
        string gate = null, match = null, name = null;
        for (int i = 0; i + 1 < args.Length; i += 2)
        {
            switch (args[i])
            {
                case "-gate": gate = args[i + 1]; break;
                case "-match": match = args[i + 1]; break;
                case "-name": name = args[i + 1]; break;
                default:
                    Console.Error.WriteLine("netsmoke: unknown flag " + args[i]);
                    return 2;
            }
        }
        if (gate == null || match == null || name == null)
        {
            Console.Error.WriteLine("usage: NetBridgeSmoke -gate http://host:port -match http://host:port -name NAME");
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
            Stopwatch clock = Stopwatch.StartNew();
            room.RunToEnd(script);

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
