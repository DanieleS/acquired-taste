using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using Playnite.SDK;
using Playnite.SDK.Data;

namespace AcquiredTaste.Exporter
{
    // Reads what two of Lacro59's extensions keep on disk, one JSON file per game in their data
    // folders. Playnite itself keeps only totals: GameActivity has the sessions, SuccessStory the
    // achievements. Read only, file by file, at export time; a file mid-write is skipped and comes
    // along with the next export.
    internal static class CompanionData
    {
        public static readonly Guid GameActivityId = Guid.Parse("afbb1a0d-04a1-4d0c-9afa-c6e42ca855b4");
        public static readonly Guid SuccessStoryId = Guid.Parse("cebe6d32-8c46-4459-b993-5a5189d60788");
        // SuccessStory's date for "unlocked, no idea when".
        private const int UnknownYear = 1982;
        private static readonly ILogger logger = LogManager.GetLogger();

        private class GaGame
        {
            public Guid Id { get; set; }
            public List<GaActivity> Items { get; set; }
        }

        private class GaActivity
        {
            // UTC, written with a Z.
            public DateTime DateSession { get; set; }
            public ulong ElapsedSeconds { get; set; }
        }

        private class SsGame
        {
            public Guid Id { get; set; }
            public List<SsAchievement> Items { get; set; }
            public bool IsIgnored { get; set; }
        }

        private class SsAchievement
        {
            public DateTime? DateUnlocked { get; set; }
        }

        public static string GameActivityFolder(IPlayniteAPI api) =>
            Path.Combine(api.Paths.ExtensionsDataPath, GameActivityId.ToString(), "GameActivity");

        public static string SuccessStoryFolder(IPlayniteAPI api) =>
            Path.Combine(api.Paths.ExtensionsDataPath, SuccessStoryId.ToString(), "SuccessStory");

        public static Dictionary<Guid, List<SessionEntry>> Sessions(IPlayniteAPI api)
        {
            var result = new Dictionary<Guid, List<SessionEntry>>();
            foreach (var path in JsonFiles(GameActivityFolder(api)))
            {
                var data = Read<GaGame>(path);
                if (data == null) continue;
                var id = data.Id != Guid.Empty ? data.Id : IdFromName(path);
                if (id == Guid.Empty) continue;
                result[id] = (data.Items ?? new List<GaActivity>())
                    .Where(a => a != null && a.ElapsedSeconds > 0 && a.DateSession.Year > 1)
                    .OrderBy(a => a.DateSession)
                    .Select(a => new SessionEntry { Start = Iso(a.DateSession), Seconds = a.ElapsedSeconds })
                    .ToList();
            }
            return result;
        }

        public static Dictionary<Guid, AchievementSummary> Achievements(IPlayniteAPI api)
        {
            var result = new Dictionary<Guid, AchievementSummary>();
            foreach (var path in JsonFiles(SuccessStoryFolder(api)))
            {
                var data = Read<SsGame>(path);
                if (data == null || data.IsIgnored || data.Items == null || data.Items.Count == 0) continue;
                var id = data.Id != Guid.Empty ? data.Id : IdFromName(path);
                if (id == Guid.Empty) continue;
                var unlocked = data.Items.Where(a => a?.DateUnlocked != null && a.DateUnlocked.Value.Year > 1).ToList();
                var dated = unlocked.Select(a => a.DateUnlocked.Value).Where(d => d.Year != UnknownYear).OrderBy(d => d).ToList();
                result[id] = new AchievementSummary
                {
                    Total = data.Items.Count,
                    Unlocked = unlocked.Count,
                    FirstUnlocked = dated.Count > 0 ? Iso(dated.First()) : null,
                    LastUnlocked = dated.Count > 0 ? Iso(dated.Last()) : null,
                };
            }
            return result;
        }

        private static IEnumerable<string> JsonFiles(string folder)
        {
            try
            {
                return Directory.Exists(folder) ? Directory.EnumerateFiles(folder, "*.json").ToList() : new List<string>();
            }
            catch (Exception e)
            {
                logger.Warn(e, $"Can't list {folder}");
                return new List<string>();
            }
        }

        private static T Read<T>(string path) where T : class
        {
            try
            {
                // Shared read: the owning extension may be writing it right now.
                using (var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete))
                using (var reader = new StreamReader(stream))
                {
                    return Serialization.FromJson<T>(reader.ReadToEnd());
                }
            }
            catch (Exception e)
            {
                logger.Debug($"Skipping {path}: {e.Message}");
                return null;
            }
        }

        private static Guid IdFromName(string path) =>
            Guid.TryParse(Path.GetFileNameWithoutExtension(path), out var id) ? id : Guid.Empty;

        // Dates without a zone are taken as UTC, as both extensions write UTC.
        public static string Iso(DateTime d)
        {
            var utc = d.Kind == DateTimeKind.Unspecified ? DateTime.SpecifyKind(d, DateTimeKind.Utc) : d.ToUniversalTime();
            return utc.ToString("yyyy-MM-dd'T'HH:mm:ss'Z'", CultureInfo.InvariantCulture);
        }

        public static string Iso(DateTime? d) => d.HasValue ? Iso(d.Value) : null;
    }
}
