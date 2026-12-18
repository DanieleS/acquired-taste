using System.Collections.Generic;

namespace AcquiredTaste.Exporter
{
    // The document the extension sends: the whole library as Playnite has it, one entry per copy.
    // Nothing is merged or cleaned here on purpose. The same game bought on Steam and on Epic is
    // two entries, and the receiver joins them through IGDB, where every store's ID points to one
    // game. Keeping the raw copies also keeps a signal: owning something twice says something.
    //
    // Dates are ISO 8601 strings in UTC; a missing value is null, never a made-up default.
    // Bump Schema when a field changes meaning or goes away; adding one is backwards compatible.
    public class LibraryExport
    {
        public int Schema { get; set; } = 1;
        public string ExportedAt { get; set; }
        // Why this export went out: "startup", "game-stopped", "daily", "manual".
        public string Reason { get; set; }
        public string Machine { get; set; }
        public string PlayniteVersion { get; set; }
        public string ExporterVersion { get; set; }
        // Whether the two extensions whose data rides along are installed and have data. False
        // means "unknown", not "zero": the receiver must not read a missing session list as
        // "never played".
        public bool HasGameActivity { get; set; }
        public bool HasSuccessStory { get; set; }
        public List<GameEntry> Games { get; set; }
    }

    public class GameEntry
    {
        // Playnite's own ID for this copy: stable across exports, the key to diff them.
        public string Id { get; set; }
        public string Name { get; set; }
        // The library that imported it ("Steam", "Epic", "GOG"…), and its plugin. Null for games
        // added by hand.
        public string Source { get; set; }
        public string PluginId { get; set; }
        // The game's ID in that store, e.g. the Steam appid. The join key towards IGDB.
        public string StoreId { get; set; }
        public List<string> Platforms { get; set; }

        public bool Hidden { get; set; }
        public bool Favorite { get; set; }
        public bool Installed { get; set; }

        public ulong PlaytimeSeconds { get; set; }
        public ulong PlayCount { get; set; }
        public string LastActivity { get; set; }
        public string Added { get; set; }
        public string Modified { get; set; }

        // Explicit judgements, when set in Playnite: the most valuable labels there are.
        public string CompletionStatus { get; set; }
        public int? UserScore { get; set; }
        public int? CriticScore { get; set; }
        public int? CommunityScore { get; set; }

        // "2019", "2019-03" or "2019-03-22": as precise as Playnite knows it.
        public string ReleaseDate { get; set; }
        public List<string> Genres { get; set; }
        public List<string> Tags { get; set; }
        public List<string> Categories { get; set; }
        public List<string> Features { get; set; }
        public List<string> Developers { get; set; }
        public List<string> Publishers { get; set; }
        public List<string> Series { get; set; }
        public List<LinkEntry> Links { get; set; }

        // From GameActivity: every session, when it started and how long it lasted. Null when
        // GameActivity has no file for this game.
        public List<SessionEntry> Sessions { get; set; }
        // From SuccessStory. Null when it has nothing for this game.
        public AchievementSummary Achievements { get; set; }
    }

    public class LinkEntry
    {
        public string Name { get; set; }
        public string Url { get; set; }
    }

    public class SessionEntry
    {
        public string Start { get; set; }
        public ulong Seconds { get; set; }
    }

    public class AchievementSummary
    {
        public int Total { get; set; }
        public int Unlocked { get; set; }
        public string FirstUnlocked { get; set; }
        public string LastUnlocked { get; set; }
    }
}
