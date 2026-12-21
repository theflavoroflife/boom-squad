using System;
using System.Collections.Generic;

namespace BoomSquad
{
    // 装饰物在场景里画成什么。形状看 id 第一个 `_` 之前的前缀，颜色看字节和 —— 和开发窗口 `crates/sim-dev/src/draw.rs`
    // 的 `worn_glyph` 同一张判据（帽 / 十字 / 环 / 点，四个颜色），所以"在窗口里看着对"和"在 Unity 里看着对"是同一个答案。
    //
    // 这个文件不碰 UnityEngine：冒烟程序（`NetBridgeSmoke -hats`）编得进、跑得到；`WormDrawer` 拿它挑几何体和颜色。
    // 不认识的 id 也画得出来（一个点）—— 场景里没有商品目录。
    public enum HatKind { Hat, Cross, Ring, Dot }

    public struct Hat
    {
        public HatKind Kind;
        // `Hats.Palette` 的下标。
        public int Colour;
    }

    public static class Hats
    {
        // 和 `draw.rs` 的 `C_WORN` 同四个颜色：金、白、薄荷、淡紫。
        public static readonly int[] Palette = { 0xFFD166, 0xFFFFFF, 0x7AFFD6, 0xC8A8FF };

        public static Hat Of(string id)
        {
            HatKind kind = HatKind.Dot;
            int cut = id.IndexOf('_');
            string prefix = cut < 0 ? id : id.Substring(0, cut);
            switch (prefix)
            {
                case "hat": kind = HatKind.Hat; break;
                case "grave": kind = HatKind.Cross; break;
                case "skin": kind = HatKind.Ring; break;
            }
            int sum = 0;
            foreach (char c in id)
                sum += (int)c;
            return new Hat { Kind = kind, Colour = sum % Palette.Length };
        }

        // 名册 → 一席一段的表，下标 = 席位 = 队伍（`Turn.accepts_from(slot)` 就是 `slot == team_of(worm)`）。没出现的席位是
        // 空数组；席位号不小于 `teams` 的丢掉（场景里只有那么多队，名册里本不该有）。名册是 null 就是 null（没拿到）。
        public static string[][] Table(RosterSeat[] seats, int teams)
        {
            if (seats == null)
                return null;
            var table = new string[teams][];
            for (int i = 0; i < teams; i++)
                table[i] = new string[0];
            foreach (RosterSeat s in seats)
            {
                if (s.Seat >= teams)
                    continue;
                table[s.Seat] = s.Worn ?? new string[0];
            }
            return table;
        }

        // 表里 `team` 那一队戴着的。表是 null、或者队号越界，都是空的。
        public static string[] OfTeam(string[][] worn, int team)
        {
            if (worn == null || team < 0 || team >= worn.Length)
                return new string[0];
            return worn[team] ?? new string[0];
        }

        // 一席戴着的写成一行（冒烟和日志用）：`hat_party,grave_cross`，没戴是 `-`。
        public static string Describe(string[] ids)
        {
            if (ids == null || ids.Length == 0)
                return "-";
            return string.Join(",", ids);
        }
    }
}
