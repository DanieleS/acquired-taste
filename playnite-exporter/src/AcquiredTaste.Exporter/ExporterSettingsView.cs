using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Data;

namespace AcquiredTaste.Exporter
{
    // Built in code rather than XAML: a handful of fields don't earn a XAML build step.
    public class ExporterSettingsView : UserControl
    {
        private readonly ExporterSettings settings;
        private readonly StackPanel panel = new StackPanel { Margin = new Thickness(20) };

        public ExporterSettingsView(ExporterSettings settings)
        {
            this.settings = settings;

            Label("Endpoint URL");
            var url = new TextBox { Width = 460, HorizontalAlignment = HorizontalAlignment.Left };
            url.SetBinding(TextBox.TextProperty, Bind(nameof(ExporterSettings.EndpointUrl)));
            panel.Children.Add(url);
            Hint("The library is POSTed here as JSON. Empty: nothing is sent; the main menu can still save the export to a file.");

            Label("Token");
            var token = new PasswordBox { Width = 300, HorizontalAlignment = HorizontalAlignment.Left, Password = settings.Token ?? "" };
            token.PasswordChanged += (s, e) => settings.Token = token.Password;
            panel.Children.Add(token);
            Hint("Sent as \"Authorization: Bearer <token>\". Kept by Playnite in plain text with the other settings.");

            Hint("Acquired Taste's: https://taste.davidespecchia.com/api/library. The ratings from the web are read beside it, at …/api/library/labels.");

            Check("Send automatically: at startup, after each game and once a day", nameof(ExporterSettings.Automatic));
            Check("Write the ratings given from the web into Playnite", nameof(ExporterSettings.WriteRatings));
            Hint("Completion status, score, and a tag for interest (Interesse: sì / boh / no). Checked every 15 minutes and before each export.");
            Check("Include hidden games", nameof(ExporterSettings.IncludeHidden));
            Check("Compress the body (gzip)", nameof(ExporterSettings.Gzip));
            Hint("Only if the receiver unpacks Content-Encoding: gzip.");

            Label("Last export");
            panel.Children.Add(new TextBlock { Text = settings.LastResult, TextWrapping = TextWrapping.Wrap });

            Content = new ScrollViewer { Content = panel, VerticalScrollBarVisibility = ScrollBarVisibility.Auto };
        }

        private Binding Bind(string path) => new Binding(path) { Source = settings, Mode = BindingMode.TwoWay, UpdateSourceTrigger = UpdateSourceTrigger.PropertyChanged };

        private void Label(string text) =>
            panel.Children.Add(new TextBlock { Text = text, Margin = new Thickness(0, 14, 0, 4), FontWeight = FontWeights.SemiBold });

        private void Hint(string text) =>
            panel.Children.Add(new TextBlock { Text = text, TextWrapping = TextWrapping.Wrap, Margin = new Thickness(0, 4, 0, 0), Opacity = 0.7, MaxWidth = 560, HorizontalAlignment = HorizontalAlignment.Left });

        private void Check(string text, string property)
        {
            var box = new CheckBox { Content = text, Margin = new Thickness(0, 12, 0, 0) };
            box.SetBinding(ToggleButton.IsCheckedProperty, Bind(property));
            panel.Children.Add(box);
        }
    }
}
