using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Controls;
using Playnite.SDK;
using Playnite.SDK.Data;
using Playnite.SDK.Events;
using Playnite.SDK.Plugins;

namespace AcquiredTaste.Exporter
{
    // Sends the whole Playnite library, with GameActivity's sessions and SuccessStory's
    // achievements, to Acquired Taste's receiver. When:
    // - a couple of minutes after Playnite starts, once the library integrations have synced;
    // - after a game stops, once GameActivity has written the session;
    // - once a day, for whatever changed in between (an import, a game hidden, a score set).
    // A full export every time rather than deltas: it's a megabyte or two, the receiver keeps
    // every one, and the history of snapshots is itself data (how playtime and judgements move).
    public class ExporterPlugin : GenericPlugin
    {
        private static readonly ILogger logger = LogManager.GetLogger();
        private static readonly TimeSpan AfterStartup = TimeSpan.FromMinutes(2);
        // GameActivity writes the session when the game closes; SuccessStory refreshes a bit later.
        private static readonly TimeSpan AfterGame = TimeSpan.FromMinutes(2);
        private static readonly TimeSpan Daily = TimeSpan.FromHours(24);
        private static readonly TimeSpan DailyCheck = TimeSpan.FromHours(1);
        private const string FailureNotification = "acquired-taste-export-failed";

        private readonly SemaphoreSlim running = new SemaphoreSlim(1, 1);
        private readonly Timer pending;
        private readonly Timer daily;
        private string pendingReason;
        private readonly object gate = new object();

        public override Guid Id { get; } = Guid.Parse("43d4b765-5e67-40e6-acc6-05dde0e414e4");

        public ExporterSettings Settings { get; }

        internal ExportState State { get; }

        public ExporterPlugin(IPlayniteAPI api) : base(api)
        {
            Properties = new GenericPluginProperties { HasSettings = true };
            State = ExportState.Load(StatePath);
            Settings = new ExporterSettings(this);
            pending = new Timer(_ => RunPending(), null, Timeout.Infinite, Timeout.Infinite);
            daily = new Timer(_ => CheckDaily(), null, Timeout.Infinite, Timeout.Infinite);
        }

        private string StatePath => Path.Combine(GetPluginUserDataPath(), "state.json");

        public override void OnApplicationStarted(OnApplicationStartedEventArgs args)
        {
            Schedule("startup", AfterStartup);
            daily.Change(DailyCheck, DailyCheck);
        }

        public override void OnGameStopped(OnGameStoppedEventArgs args) => Schedule("game-stopped", AfterGame);

        public override void OnApplicationStopped(OnApplicationStoppedEventArgs args)
        {
            pending.Dispose();
            daily.Dispose();
        }

        public override ISettings GetSettings(bool firstRunSettings) => Settings;

        public override UserControl GetSettingsView(bool firstRunSettings) => new ExporterSettingsView(Settings);

        public override IEnumerable<MainMenuItem> GetMainMenuItems(GetMainMenuItemsArgs args)
        {
            yield return new MainMenuItem
            {
                MenuSection = "@Acquired Taste",
                Description = "Send the library now",
                Action = _ => Task.Run(() => Export("manual", interactive: true)),
            };
            yield return new MainMenuItem
            {
                MenuSection = "@Acquired Taste",
                Description = "Save the export to a file…",
                Action = _ => SaveToFile(),
            };
        }

        // Several triggers close together (a few short games in a row) make one export.
        private void Schedule(string reason, TimeSpan delay)
        {
            if (!Settings.Automatic) return;
            lock (gate)
            {
                pendingReason = reason;
                pending.Change(delay, Timeout.InfiniteTimeSpan);
            }
        }

        private void RunPending()
        {
            string reason;
            lock (gate)
            {
                reason = pendingReason ?? "automatic";
                pendingReason = null;
            }
            Export(reason, interactive: false);
        }

        private void CheckDaily()
        {
            if (!Settings.Automatic) return;
            var last = State.LastSuccess;
            if (last == null || DateTime.UtcNow - last.Value >= Daily) Export("daily", interactive: false);
        }

        private void Export(string reason, bool interactive)
        {
            var url = (Settings.EndpointUrl ?? "").Trim();
            if (url.Length == 0)
            {
                if (interactive) PlayniteApi.Dialogs.ShowMessage("Set the endpoint URL in the extension settings first.", "Acquired Taste");
                return;
            }
            // One export at a time; a trigger that finds one running is covered by it.
            if (!running.Wait(0)) return;
            try
            {
                var started = DateTime.UtcNow;
                var export = ExportBuilder.Build(PlayniteApi, reason, Settings.IncludeHidden);
                var json = Serialization.ToJson(export);
                var result = Sender.Send(url, Settings.Token, json, Settings.Gzip).GetAwaiter().GetResult();
                State.Record(started, true, $"{reason}: {export.Games.Count} games, {json.Length / 1024} KB, {result}");
                PlayniteApi.Notifications.Remove(FailureNotification);
                if (interactive) PlayniteApi.Dialogs.ShowMessage($"Sent {export.Games.Count} games ({result}).", "Acquired Taste");
            }
            catch (Exception e)
            {
                var message = e is AggregateException a && a.InnerException != null ? a.InnerException.Message : e.Message;
                logger.Warn(e, "Export failed");
                State.Record(DateTime.UtcNow, false, $"{reason}: {message}");
                PlayniteApi.Notifications.Add(new NotificationMessage(FailureNotification, $"Acquired Taste: the export didn't go through. {message}", NotificationType.Error));
                if (interactive) PlayniteApi.Dialogs.ShowErrorMessage(message, "Acquired Taste");
            }
            finally
            {
                State.Save(StatePath);
                running.Release();
            }
        }

        private void SaveToFile()
        {
            var path = PlayniteApi.Dialogs.SaveFile("JSON|*.json");
            if (string.IsNullOrEmpty(path)) return;
            try
            {
                var export = ExportBuilder.Build(PlayniteApi, "manual", Settings.IncludeHidden);
                File.WriteAllText(path, Serialization.ToJson(export, formatted: true), new UTF8Encoding(false));
                PlayniteApi.Dialogs.ShowMessage($"Saved {export.Games.Count} games to {path}.", "Acquired Taste");
            }
            catch (Exception e)
            {
                logger.Warn(e, "Saving the export failed");
                PlayniteApi.Dialogs.ShowErrorMessage(e.Message, "Acquired Taste");
            }
        }
    }

    // What the last exports did, for the settings page and the daily check. Kept beside the
    // settings, in the extension's data folder.
    internal class ExportState
    {
        public DateTime? LastSuccess { get; set; }
        public DateTime? LastAttempt { get; set; }
        public string LastMessage { get; set; }
        public bool LastOk { get; set; }

        public void Record(DateTime when, bool ok, string message)
        {
            LastAttempt = when;
            LastOk = ok;
            LastMessage = message;
            if (ok) LastSuccess = when;
        }

        public string Describe()
        {
            if (LastAttempt == null) return "Never sent.";
            var when = LastAttempt.Value.ToLocalTime().ToString("g", CultureInfo.CurrentCulture);
            return (LastOk ? "OK, " : "Failed, ") + when + " — " + LastMessage;
        }

        public static ExportState Load(string path)
        {
            try
            {
                return File.Exists(path) ? Serialization.FromJsonFile<ExportState>(path) ?? new ExportState() : new ExportState();
            }
            catch (Exception)
            {
                return new ExportState();
            }
        }

        public void Save(string path)
        {
            try
            {
                Directory.CreateDirectory(Path.GetDirectoryName(path));
                File.WriteAllText(path, Serialization.ToJson(this));
            }
            catch (Exception e)
            {
                LogManager.GetLogger().Warn(e, "Can't save the export state");
            }
        }
    }
}
