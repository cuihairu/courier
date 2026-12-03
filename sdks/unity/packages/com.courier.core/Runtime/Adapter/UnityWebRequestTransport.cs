// L3 Adapter: ITransport implemented over UnityWebRequest (layers.md L3 "Network").
// The scope header / Bearer / envelope parsing all belong to L2; here we only handle sending and timeout.
// 4xx/5xx carry a response and are returned as-is for L2 to unwrap the envelope; only a network-level failure (no response) throws TransportException.
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using UnityEngine.Networking;

namespace Courier.Adapter
{
    public sealed class UnityWebRequestTransport : ITransport
    {
        public async Task<TransportResponse> SendAsync(TransportRequest request,
            CancellationToken cancellationToken)
        {
            var webRequest = new UnityWebRequest(request.Url, request.Method);
            if (!string.IsNullOrEmpty(request.JsonBody))
            {
                webRequest.uploadHandler = new UploadHandlerRaw(
                    System.Text.Encoding.UTF8.GetBytes(request.JsonBody));
                webRequest.uploadHandler.contentType = "application/json";
            }
            webRequest.downloadHandler = new DownloadHandlerBuffer();
            if (request.Headers != null)
            {
                foreach (var kv in request.Headers)
                {
                    webRequest.SetRequestHeader(kv.Key, kv.Value);
                }
            }
            // UnityWebRequest measures timeout in seconds; less than 1s is clamped to 1s (contract timeoutMs is in milliseconds).
            webRequest.timeout = Math.Max(1, request.TimeoutMs / 1000);

            // Cancellation: after Abort, SendWebRequest ends as ConnectionError, normalized through TransportException.
            using (cancellationToken.Register(() => webRequest.Abort()))
            {
                var operation = webRequest.SendWebRequest();
                while (!operation.isDone)
                {
                    await Task.Yield().ConfigureAwait(false);
                }
            }

            try
            {
                if (webRequest.result == UnityWebRequest.Result.ConnectionError ||
                    webRequest.result == UnityWebRequest.Result.DataProcessingError)
                {
                    throw new TransportException(webRequest.error ?? "request failed", null);
                }

                var headers = new Dictionary<string, string>();
                var responseHeaders = webRequest.GetResponseHeaders();
                if (responseHeaders != null)
                {
                    foreach (var kv in responseHeaders)
                    {
                        headers[kv.Key] = kv.Value;
                    }
                }
                return new TransportResponse
                {
                    StatusCode = (int)webRequest.responseCode,
                    Headers = headers,
                    Body = webRequest.downloadHandler.text
                };
            }
            finally
            {
                webRequest.Dispose();
            }
        }
    }
}
