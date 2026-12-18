using System;
using System.IO;
using System.IO.Compression;
using System.Net;
using System.Net.Http;
using System.Net.Http.Headers;
using System.Text;
using System.Threading.Tasks;

namespace AcquiredTaste.Exporter
{
    // POSTs the export as JSON to whatever receives it. The receiver is deliberately not baked in:
    // an n8n webhook today, the taste engine's own service tomorrow; all it needs is a URL that
    // takes a JSON body and, optionally, checks a bearer token.
    internal static class Sender
    {
        private static readonly HttpClient client = new HttpClient { Timeout = TimeSpan.FromSeconds(60) };

        static Sender()
        {
            // .NET Framework 4.6.2 doesn't offer TLS 1.2 unless asked, and most servers want it.
            ServicePointManager.SecurityProtocol |= SecurityProtocolType.Tls12;
        }

        public static async Task<string> Send(string url, string token, string json, bool gzip)
        {
            var bytes = Encoding.UTF8.GetBytes(json);
            HttpContent content;
            if (gzip)
            {
                using (var buffer = new MemoryStream())
                {
                    using (var z = new GZipStream(buffer, CompressionLevel.Optimal, leaveOpen: true))
                    {
                        z.Write(bytes, 0, bytes.Length);
                    }
                    content = new ByteArrayContent(buffer.ToArray());
                }
                content.Headers.ContentEncoding.Add("gzip");
            }
            else
            {
                content = new ByteArrayContent(bytes);
            }
            content.Headers.ContentType = new MediaTypeHeaderValue("application/json") { CharSet = "utf-8" };

            using (var request = new HttpRequestMessage(HttpMethod.Post, url) { Content = content })
            {
                if (!string.IsNullOrWhiteSpace(token))
                {
                    request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", token.Trim());
                }
                using (var response = await client.SendAsync(request).ConfigureAwait(false))
                {
                    if (!response.IsSuccessStatusCode)
                    {
                        var body = await response.Content.ReadAsStringAsync().ConfigureAwait(false);
                        if (body.Length > 300) body = body.Substring(0, 300) + "…";
                        throw new InvalidOperationException($"HTTP {(int)response.StatusCode} {response.ReasonPhrase}: {body}");
                    }
                    return $"HTTP {(int)response.StatusCode}";
                }
            }
        }
    }
}
