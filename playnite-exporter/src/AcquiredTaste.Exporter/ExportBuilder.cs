using System;
using System.Collections.Generic;
using System.Globalization;
using System.Linq;
using Playnite.SDK;
using Playnite.SDK.Models;

namespace AcquiredTaste.Exporter
{
    internal static class ExportBuilder
    {
        public static LibraryExport Build(IPlayniteAPI api, string reason, bool includeHidden)
        {
            var sessions = CompanionData.Sessions(api);
            var achievements = CompanionData.Achievements(api);
            var games = api.Database.Games.ToList();
            return new LibraryExport
            {
                ExportedAt = CompanionData.Iso(DateTime.UtcNow),
                Reason = reason,
                Machine = Environment.MachineName,
                PlayniteVersion = api.ApplicationInfo.ApplicationVersion?.ToString(),
                ExporterVersion = typeof(ExportBuilder).Assembly.GetName().Version?.ToString(3),
                HasGameActivity = sessions.Count > 0,
                HasSuccessStory = achievements.Count > 0,
                Games = games
                    .Where(g => includeHidden || !g.Hidden)
                    .OrderBy(g => g.Name, StringComparer.OrdinalIgnoreCase)
                    .Select(g => Entry(g, sessions, achievements))
                    .ToList(),
            };
        }

        private static GameEntry Entry(Game g, Dictionary<Guid, List<SessionEntry>> sessions, Dictionary<Guid, AchievementSummary> achievements)
        {
            sessions.TryGetValue(g.Id, out var s);
            achievements.TryGetValue(g.Id, out var a);
            return new GameEntry
            {
                Id = g.Id.ToString(),
                Name = g.Name,
                Source = g.Source?.Name,
                PluginId = g.PluginId == Guid.Empty ? null : g.PluginId.ToString(),
                StoreId = string.IsNullOrEmpty(g.GameId) ? null : g.GameId,
                // The specification ID ("pc_windows", "nintendo_switch") is stable across
                // languages and renames; the name is the fallback for platforms added by hand.
                Platforms = Names(g.Platforms?.Select(p => !string.IsNullOrEmpty(p.SpecificationId) ? p.SpecificationId : p.Name)),
                Hidden = g.Hidden,
                Favorite = g.Favorite,
                Installed = g.IsInstalled,
                PlaytimeSeconds = g.Playtime,
                PlayCount = g.PlayCount,
                LastActivity = CompanionData.Iso(g.LastActivity),
                Added = CompanionData.Iso(g.Added),
                Modified = CompanionData.Iso(g.Modified),
                CompletionStatus = g.CompletionStatus?.Name,
                UserScore = g.UserScore,
                CriticScore = g.CriticScore,
                CommunityScore = g.CommunityScore,
                ReleaseDate = Release(g.ReleaseDate),
                Genres = Names(g.Genres?.Select(x => x.Name)),
                Tags = Names(g.Tags?.Select(x => x.Name)),
                Categories = Names(g.Categories?.Select(x => x.Name)),
                Features = Names(g.Features?.Select(x => x.Name)),
                Developers = Names(g.Developers?.Select(x => x.Name)),
                Publishers = Names(g.Publishers?.Select(x => x.Name)),
                Series = Names(g.Series?.Select(x => x.Name)),
                Links = g.Links?.Where(l => l != null && !string.IsNullOrEmpty(l.Url))
                    .Select(l => new LinkEntry { Name = l.Name, Url = l.Url }).ToList(),
                Sessions = s,
                Achievements = a,
            };
        }

        private static List<string> Names(IEnumerable<string> names) =>
            names?.Where(n => !string.IsNullOrWhiteSpace(n)).Distinct().OrderBy(n => n, StringComparer.OrdinalIgnoreCase).ToList();

        private static string Release(ReleaseDate? date)
        {
            if (!date.HasValue) return null;
            var d = date.Value;
            if (d.Day.HasValue && d.Month.HasValue) return d.Date.ToString("yyyy-MM-dd", CultureInfo.InvariantCulture);
            if (d.Month.HasValue) return string.Format(CultureInfo.InvariantCulture, "{0:D4}-{1:D2}", d.Year, d.Month.Value);
            return d.Year.ToString("D4", CultureInfo.InvariantCulture);
        }
    }
}
