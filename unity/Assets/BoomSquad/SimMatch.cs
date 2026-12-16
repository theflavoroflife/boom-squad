using System;
using System.Runtime.InteropServices;

namespace BoomSquad
{
    // Call from the owning game thread. This class keeps State opaque.
    public sealed class SimMatch : IDisposable
    {
        private const uint SupportedVersion = 3;
        private const int EventHeaderSize = 8; // u32 length, u32 dropped
        private static readonly int HeaderSize = Marshal.SizeOf<RenderHeader>();
        private static readonly int WormSize = Marshal.SizeOf<WormView>();
        private static readonly int ProjectileSize = Marshal.SizeOf<ProjectileView>();

        private readonly SimBuffer state, scratch, events, view;
        private readonly int eventSize, eventCapacity, projectileOffset, girderOffset;
        private RenderHeader header;

        public uint Tick => header.Tick;
        public TurnView Turn => header.Turn;
        public int ProjectileCount => checked((int)header.ProjectileCount);
        public int ProjectileCapacity { get; }
        public int WormCapacity { get; }
        public int TeamCapacity { get; }
        public int EventCount { get; private set; }
        public uint DroppedEvents { get; private set; }
        public TerrainRect MapBounds { get; }
        public byte SolidThreshold { get; }

        public static SimSpec LocalSpec(ulong seed)
        {
            VerifyVersionAndSpec();
            SimSpec spec;
            Check("sim_local_spec", SimNative.sim_local_spec(seed, out spec));
            return spec;
        }

        public SimMatch(SimSpec spec, ulong mapSeed)
        {
            VerifyVersionAndSpec();
            VerifySize("InputFrame", Marshal.SizeOf<SimInput>(), SimNative.sim_input_frame_size());
            VerifySize("Turn", Marshal.SizeOf<TurnView>(), SimNative.sim_turn_size());
            VerifySize("WormView", WormSize, SimNative.sim_worm_view_size());
            VerifySize("ProjView", ProjectileSize, SimNative.sim_proj_view_size());
            VerifySize("Rect", Marshal.SizeOf<TerrainRect>(), SimNative.sim_rect_size());
            WormCapacity = checked((int)SimNative.sim_max_worms());
            ProjectileCapacity = checked((int)SimNative.sim_max_proj_view());
            TeamCapacity = checked((int)SimNative.sim_max_teams());
            projectileOffset = checked(HeaderSize + WormCapacity * WormSize);
            // After the projectiles: girder limit (u16), girders left per team (u16 * teams), 2 bytes of padding.
            girderOffset = checked(projectileOffset + ProjectileCapacity * ProjectileSize);
            uint viewSize = SimNative.sim_render_view_size();
            VerifySize("RenderView", checked(girderOffset + 2 + 2 * TeamCapacity + 2), viewSize);

            uint eventBufferSize = SimNative.sim_event_buf_size();
            eventSize = checked((int)SimNative.sim_event_size());
            int eventBytes = checked((int)eventBufferSize - EventHeaderSize);
            if (eventSize <= 0 || eventBytes < 0 || eventBytes % eventSize != 0)
                throw new InvalidOperationException("Simulator event buffer has an incompatible layout.");
            eventCapacity = eventBytes / eventSize;
            MapBounds = new TerrainRect
            {
                X1 = checked((ushort)SimNative.sim_terrain_w()),
                Y1 = checked((ushort)SimNative.sim_terrain_h())
            };
            SolidThreshold = checked((byte)SimNative.sim_terrain_solid());

            try
            {
                state = new SimBuffer(SimNative.sim_state_size());
                scratch = new SimBuffer(SimNative.sim_scratch_size());
                events = new SimBuffer(eventBufferSize);
                view = new SimBuffer(viewSize);
                Check("sim_init", SimNative.sim_init(state, ref spec));
                Check("sim_load_test_map", SimNative.sim_load_test_map(state, mapSeed));
                Check("sim_load_default_weapons", SimNative.sim_load_default_weapons(state));
                int placed = SimNative.sim_place_worms(state, ref spec);
                if (placed <= 0)
                    throw new InvalidOperationException("sim_place_worms placed no worms (" + placed + ").");
                RefreshView();
            }
            catch
            {
                Dispose();
                throw;
            }
        }

        public bool IsOver => SimNative.sim_game_over(state) != 0;
        public bool AcceptsInput(byte slot) => SimNative.sim_accepts_input(state, slot) != 0;
        public ulong StateHash() => SimNative.sim_hash(state);

        // Only the first count frames are used. The caller may reuse the same array.
        public void Step(SimInput[] inputs, int count)
        {
            if (count < 0 || count > (inputs == null ? 0 : inputs.Length))
                throw new ArgumentOutOfRangeException(nameof(count));
            Check("sim_step_ffi", SimNative.sim_step_ffi(state, scratch, inputs, (uint)count, events));
            IntPtr start = events.DangerousGetHandle();
            EventCount = Marshal.ReadInt32(start);
            DroppedEvents = unchecked((uint)Marshal.ReadInt32(start, 4));
            GC.KeepAlive(events);
            if (EventCount < 0 || EventCount > eventCapacity)
                throw new InvalidOperationException("Simulator returned an invalid event count.");
            RefreshView();
        }

        public WormView Worm(int slot) => ReadView<WormView>(slot, WormCapacity, HeaderSize, WormSize);

        // An alive projectile can occupy any slot, even when ProjectileCount is one.
        public ProjectileView Projectile(int slot) =>
            ReadView<ProjectileView>(slot, ProjectileCapacity, projectileOffset, ProjectileSize);

        // Girders a team may lay in a match; 0 means unlimited (the table has no girder weapon either).
        public ushort GirderLimit => unchecked((ushort)Marshal.ReadInt16(BufferAddress(view), girderOffset));

        // Girders a team has not laid yet. Unlimited reads as ushort.MaxValue, never 0.
        public ushort GirdersLeft(int team)
        {
            CheckIndex(team, TeamCapacity);
            ushort left = unchecked((ushort)Marshal.ReadInt16(BufferAddress(view), checked(girderOffset + 2 + 2 * team)));
            GC.KeepAlive(view);
            return left;
        }

        // Valid indices refer to the last step. Other event kinds return an empty rectangle.
        public TerrainRect CarvedRect(int eventIndex)
        {
            CheckIndex(eventIndex, EventCount);
            TerrainRect rect;
            IntPtr entry = IntPtr.Add(BufferAddress(events), EventHeaderSize + eventIndex * eventSize);
            int result = SimNative.sim_carved_rect(entry, out rect);
            GC.KeepAlive(events);
            Check("sim_carved_rect", result);
            return rect;
        }

        // Rows are tightly packed, starting at (X0,Y0) in simulation coordinates.
        public int ReadTerrain(TerrainRect rect, byte[] destination)
        {
            if (destination == null)
                throw new ArgumentNullException(nameof(destination));
            if (rect.X1 < rect.X0 || rect.Y1 < rect.Y0 || rect.X1 > MapBounds.X1 || rect.Y1 > MapBounds.Y1)
                throw new ArgumentOutOfRangeException(nameof(rect));
            int length = checked(rect.Width * rect.Height);
            if (destination.Length < length)
                throw new ArgumentException("Terrain buffer is too small.", nameof(destination));
            if (length == 0)
                return 0;

            uint written = SimNative.sim_terrain_blit(state, rect.X0, rect.Y0, rect.X1, rect.Y1,
                destination, (uint)length);
            if (written != length)
                throw new InvalidOperationException("Simulator returned incomplete terrain.");
            return length;
        }

        public void Dispose()
        {
            view?.Dispose();
            events?.Dispose();
            scratch?.Dispose();
            state?.Dispose();
        }

        private void RefreshView()
        {
            Check("sim_render_view", SimNative.sim_render_view(state, view));
            header = Marshal.PtrToStructure<RenderHeader>(view.DangerousGetHandle());
            GC.KeepAlive(view);
        }

        private T ReadView<T>(int slot, int capacity, int offset, int size) where T : struct
        {
            CheckIndex(slot, capacity);
            T value = Marshal.PtrToStructure<T>(IntPtr.Add(BufferAddress(view), offset + slot * size));
            GC.KeepAlive(view);
            return value;
        }

        private static IntPtr BufferAddress(SimBuffer buffer)
        {
            if (buffer.IsClosed)
                throw new ObjectDisposedException(nameof(SimMatch));
            return buffer.DangerousGetHandle();
        }

        private static void CheckIndex(int index, int capacity)
        {
            if (index < 0 || index >= capacity)
                throw new ArgumentOutOfRangeException(nameof(index));
        }

        private static void VerifyVersionAndSpec()
        {
            uint version = SimNative.sim_version();
            if (version != SupportedVersion)
                throw new InvalidOperationException("Unsupported simulator version " + version + ".");
            VerifySize("SimSpec", Marshal.SizeOf<SimSpec>(), SimNative.sim_spec_size());
        }

        private static void VerifySize(string name, int managed, uint native)
        {
            if (managed != native)
                throw new InvalidOperationException(name + " size mismatch (" + managed + " vs " + native + ").");
        }

        private static void Check(string operation, int result)
        {
            if (result != 0)
                throw new InvalidOperationException(operation + " failed (" + result + ").");
        }
    }
}
