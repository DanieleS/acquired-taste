using System;
using System.Collections.Generic;
using Playnite.SDK;
using Playnite.SDK.Data;

namespace AcquiredTaste.Exporter
{
    public class ExporterSettings : ObservableObject, ISettings
    {
        private readonly ExporterPlugin plugin;
        private ExporterSettings editing;

        // Where the export is POSTed. Empty: nothing is sent, the menu can still save it to a file.
        private string endpointUrl = "";
        public string EndpointUrl { get => endpointUrl; set => SetValue(ref endpointUrl, value); }

        // Sent as "Authorization: Bearer <token>". Stored by Playnite in the extension's data
        // folder in plain text, like every extension setting: a token for this one receiver only.
        private string token = "";
        public string Token { get => token; set => SetValue(ref token, value); }

        // Off by default, for receivers that don't unpack a gzip body. Acquired Taste's service does.
        private bool gzip;
        public bool Gzip { get => gzip; set => SetValue(ref gzip, value); }

        // Hiding a game is itself a judgement, so hidden games go along unless turned off.
        private bool includeHidden = true;
        public bool IncludeHidden { get => includeHidden; set => SetValue(ref includeHidden, value); }

        // Write into Playnite the ratings given from the web app (status, score, interest tag).
        private bool writeRatings = true;
        public bool WriteRatings { get => writeRatings; set => SetValue(ref writeRatings, value); }

        // Send on startup, after each session and once a day. Off: only by hand, from the menu.
        private bool automatic = true;
        public bool Automatic { get => automatic; set => SetValue(ref automatic, value); }

        // For Playnite's deserializer.
        public ExporterSettings()
        {
        }

        public ExporterSettings(ExporterPlugin plugin)
        {
            this.plugin = plugin;
            var saved = plugin.LoadPluginSettings<ExporterSettings>();
            if (saved != null) CopyFrom(saved);
        }

        [DontSerialize]
        public string LastResult => plugin?.State.Describe() ?? "";

        public void BeginEdit()
        {
            editing = new ExporterSettings();
            editing.CopyFrom(this);
        }

        public void CancelEdit()
        {
            if (editing != null) CopyFrom(editing);
        }

        public void EndEdit() => plugin.SavePluginSettings(this);

        public bool VerifySettings(out List<string> errors)
        {
            errors = new List<string>();
            var url = (EndpointUrl ?? "").Trim();
            if (url.Length > 0 && (!Uri.TryCreate(url, UriKind.Absolute, out var uri) || (uri.Scheme != "http" && uri.Scheme != "https")))
            {
                errors.Add("The endpoint must be an http:// or https:// URL.");
            }
            return errors.Count == 0;
        }

        private void CopyFrom(ExporterSettings other)
        {
            EndpointUrl = other.EndpointUrl;
            Token = other.Token;
            Gzip = other.Gzip;
            IncludeHidden = other.IncludeHidden;
            Automatic = other.Automatic;
            WriteRatings = other.WriteRatings;
        }
    }
}
