using System;
using System.Runtime.InteropServices;
using BoomSquad;

internal static class SimBridgeSmoke
{
    [DllImport(SimNative.Library, CallingConvention = SimNative.Convention)]
    private static extern int sim_golden_spec(out SimSpec spec);
    [DllImport(SimNative.Library, CallingConvention = SimNative.Convention)]
    private static extern uint sim_golden_ticks();
    [DllImport(SimNative.Library, CallingConvention = SimNative.Convention)]
    private static extern ulong sim_golden_map_seed();
    [DllImport(SimNative.Library, CallingConvention = SimNative.Convention)]
    private static extern ulong sim_golden_hash();
    [DllImport(SimNative.Library, CallingConvention = SimNative.Convention)]
    private static extern uint sim_golden_script_len();
    [DllImport(SimNative.Library, CallingConvention = SimNative.Convention)]
    private static extern uint sim_golden_script([Out] SimInput[] inputs, uint capacity);

    private static void Main()
    {
        SimSpec spec;
        Require(sim_golden_spec(out spec) == 0, "Golden spec could not be read.");
        SimSpec defaults = SimMatch.LocalSpec(spec.Seed);
        Require(defaults.Seed == spec.Seed && defaults.TurnTicks > spec.TurnTicks,
            "Local spec has incorrect defaults.");
        CheckLocalMatch(defaults);
        uint ticks = sim_golden_ticks();
        uint inputCount = sim_golden_script_len();
        var script = new SimInput[inputCount];
        Require(sim_golden_script(script, inputCount) == inputCount, "Golden input could not be read.");
        Require(script[0].Kind == Intent.Move && script[0].Tick == 1 && script[0].X == 1,
            "Golden input has an incorrect managed layout.");
        // Write one input explicitly on the C# side, leaving its padding zeroed.
        script[0] = new SimInput { Kind = Intent.Move, Tick = 1, Slot = 0, X = 1 };

        using (var match = new SimMatch(spec, sim_golden_map_seed()))
        {
            Require(match.Tick == 0 && match.Worm(0).Alive == 1 && match.Worm(0).Hp == spec.WormHp,
                "Initial worm projection is incorrect.");
            // The girder tail sits after the projectiles: a wrong offset would read projectile bytes, not 3.
            Require(match.TeamCapacity == 4 && match.GirderLimit == 3 && match.GirdersLeft(0) == 3
                && match.GirdersLeft(3) == 3,
                "Initial girder projection is incorrect.");
            var bounds = match.MapBounds;
            int mapSize = bounds.Width * bounds.Height;
            var initial = new byte[mapSize];
            var patched = new byte[mapSize];
            var region = new byte[mapSize];
            match.ReadTerrain(bounds, initial);
            Array.Copy(initial, patched, mapSize);
            Require(Array.Exists(initial, density => density >= match.SolidThreshold),
                "Initial map has no terrain.");

            int next = 0;
            int carved = 0;
            bool sawProjectile = false;
            var frames = new SimInput[script.Length];
            for (uint tick = 0; tick < ticks; tick++)
            {
                int count = 0;
                while (next < script.Length && script[next].Tick == tick)
                    frames[count++] = script[next++];
                match.Step(count == 0 ? null : frames, count);
                Require(match.Tick == tick + 1 && match.DroppedEvents == 0, "Invalid tick or lost events.");
                if (match.ProjectileCount > 0 && !sawProjectile)
                {
                    for (int slot = 0; slot < match.ProjectileCapacity; slot++)
                        sawProjectile |= match.Projectile(slot).Alive != 0;
                }
                for (int i = 0; i < match.EventCount; i++)
                {
                    TerrainRect rect = match.CarvedRect(i);
                    if (rect.Width == 0 || rect.Height == 0)
                        continue;
                    Require(match.ReadTerrain(rect, region) == rect.Width * rect.Height, "Incomplete terrain rectangle.");
                    for (int y = 0; y < rect.Height; y++)
                        Array.Copy(region, y * rect.Width, patched,
                            (rect.Y0 + y) * bounds.Width + rect.X0, rect.Width);
                    carved++;
                }
            }

            // The scenario ends during turn 8 (seven boundaries crossed), and turn 7 spent one of
            // team 0's girders: the tail the bridge reads must have moved with it.
            Require(next == script.Length && sawProjectile && carved > 0 && match.Turn.Index == 8
                && match.GirdersLeft(0) == 2 && match.GirdersLeft(1) == 3,
                "The golden scenario did not exercise the expected presentation paths.");
            match.ReadTerrain(bounds, region);
            bool changed = false;
            for (int i = 0; i < mapSize; i++)
            {
                Require(region[i] == patched[i], "Terrain rectangles disagreed with the whole map.");
                changed |= initial[i] != patched[i];
            }
            Require(changed, "No terrain was destroyed.");
            ulong hash = match.StateHash();
            Require(hash == sim_golden_hash(), "Golden hash mismatch: " + hash.ToString("x16"));
            Console.WriteLine("C# sim bridge OK: {0} ticks, {1} terrain updates, hash 0x{2:x16}", ticks, carved, hash);
        }
    }

    private static void CheckLocalMatch(SimSpec defaults)
    {
        const ulong mapSeed = 27;
        SimSpec solo = defaults;
        solo.Teams = 1;
        using (var match = new SimMatch(defaults, mapSeed))
        using (var singleTeam = new SimMatch(solo, mapSeed))
        {
            match.Step(null, 0);
            Require(match.Turn.Index == 1 && match.AcceptsInput(match.Worm(match.Turn.Worm).Team),
                "The local match did not accept input after opening the turn.");
            Require(!match.IsOver && singleTeam.Tick == 0, "Separate matches interfered.");
            singleTeam.Step(null, 0);
            Require(singleTeam.IsOver, "The simulator did not report the one-team result.");
        }
    }

    private static void Require(bool condition, string message)
    {
        if (!condition)
            throw new InvalidOperationException(message);
    }
}
