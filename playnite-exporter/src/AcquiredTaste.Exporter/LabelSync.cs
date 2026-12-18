using System;
using System.Collections.Generic;
using System.Linq;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Threading.Tasks;
using Playnite.SDK;
using Playnite.SDK.Data;
using Playnite.SDK.Models;

namespace AcquiredTaste.Exporter
{
    // Writes into Playnite the ratings given from Acquired Taste's web app to games Playnite holds:
    // completion status, user score and the interest tag. The service decides what to write, names
    // included; this only applies it. The export that follows shows the service Playnite holding
    // them, and from then on Playnite is the source of truth again.
    internal static class LabelSync
    {
        private static readonly ILogger logger = LogManager.GetLogger();
        private static readonly HttpClient client = new HttpClient { Timeout = TimeSpan.FromSeconds(30) };

        static LabelSync()
        {
            ServicePointManager.SecurityProtocol |= SecurityProtocolType.Tls12;
        }

        public class Pending
        {
            public List<Label> Labels { get; set; } = new List<Label>();
            [SerializationPropertyName("interest_tags")]
            public List<string> InterestTags { get; set; } = new List<string>();
        }

        public class Label
        {
            [SerializationPropertyName("game_id")]
            public Guid GameId { get; set; }
            public string Name { get; set; }
            // Completion status name; null: leave it as it is.
            public string Status { get; set; }
            // 0-100; null: leave it as it is.
            public int? Score { get; set; }
            // One of InterestTags, or null for none of them.
            [SerializationPropertyName("interest_tag")]
            public string InterestTag { get; set; }
        }

        // The labels endpoint sits beside the export's: <endpoint>/labels.
        public static string LabelsUrl(string endpoint) => endpoint.Trim().TrimEnd('/') + "/labels";

        public static async Task<Pending> Fetch(string endpoint, string token)
        {
            using (var request = new HttpRequestMessage(HttpMethod.Get, LabelsUrl(endpoint)))
            {
                if (!string.IsNullOrWhiteSpace(token))
                {
                    request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token.Trim());
                }
                using (var response = await client.SendAsync(request).ConfigureAwait(false))
                {
                    var body = await response.Content.ReadAsStringAsync().ConfigureAwait(false);
                    if (!response.IsSuccessStatusCode)
                    {
                        if (body.Length > 300) body = body.Substring(0, 300) + "…";
                        throw new InvalidOperationException($"labels: HTTP {(int)response.StatusCode} {response.ReasonPhrase}: {body}");
                    }
                    return Serialization.FromJson<Pending>(body) ?? new Pending();
                }
            }
        }

        // Returns how many games changed. A game Playnite no longer has, or a status name it doesn't
        // know, is skipped and logged: the rating stays pending and is tried again next time.
        public static int Apply(IPlayniteAPI api, Pending pending)
        {
            if (pending.Labels.Count == 0) return 0;
            var db = api.Database;
            var interestTagIds = new HashSet<Guid>(db.Tags
                .Where(t => pending.InterestTags.Contains(t.Name, StringComparer.OrdinalIgnoreCase))
                .Select(t => t.Id));
            var changed = new List<Game>();

            foreach (var label in pending.Labels)
            {
                var game = db.Games.Get(label.GameId);
                if (game == null)
                {
                    logger.Info($"Rating for {label.Name} ({label.GameId}): the game isn't in Playnite any more");
                    continue;
                }
                var dirty = false;

                if (label.Status != null)
                {
                    var status = db.CompletionStatuses.FirstOrDefault(s => string.Equals(s.Name, label.Status, StringComparison.OrdinalIgnoreCase));
                    if (status == null)
                    {
                        logger.Warn($"Rating for {game.Name}: no completion status called \"{label.Status}\" in Playnite");
                    }
                    else if (game.CompletionStatusId != status.Id)
                    {
                        game.CompletionStatusId = status.Id;
                        dirty = true;
                    }
                }

                if (label.Score != null && game.UserScore != label.Score)
                {
                    game.UserScore = label.Score;
                    dirty = true;
                }

                // Interest: exactly the tag the rating names, none of the others.
                var tags = game.TagIds ?? new List<Guid>();
                var wanted = label.InterestTag == null ? (Guid?)null : TagId(db, label.InterestTag, interestTagIds);
                var kept = tags.Where(id => !interestTagIds.Contains(id) || id == wanted).ToList();
                if (wanted != null && !kept.Contains(wanted.Value)) kept.Add(wanted.Value);
                if (kept.Count != tags.Count || kept.Except(tags).Any())
                {
                    game.TagIds = kept;
                    dirty = true;
                }

                if (dirty) changed.Add(game);
            }

            if (changed.Count > 0)
            {
                using (db.BufferedUpdate())
                {
                    foreach (var game in changed) db.Games.Update(game);
                }
                logger.Info($"Wrote {changed.Count} ratings from Acquired Taste: {string.Join(", ", changed.Select(g => g.Name))}");
            }
            return changed.Count;
        }

        // The tag with this name, created the first time it's needed.
        private static Guid TagId(IGameDatabaseAPI db, string name, HashSet<Guid> interestTagIds)
        {
            var tag = db.Tags.FirstOrDefault(t => string.Equals(t.Name, name, StringComparison.OrdinalIgnoreCase));
            if (tag == null)
            {
                tag = new Tag(name);
                db.Tags.Add(tag);
            }
            interestTagIds.Add(tag.Id);
            return tag.Id;
        }
    }
}
