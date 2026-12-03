// L3 Adapter: streaming SSE wiring over UnityWebRequest (ISseSource implementation, messages channel).
// Orchestration (backoff / reconnect / parsing) all lives in the pure logic pieces (Core/SseStream + Service/SseStreamClient,
// covered by dotnet unit tests); this piece only does the engine connection and line-by-line reading.
// Constraints: SendWebRequest must be called on the main thread (Unity limit), so RunAsync starts on the main thread;
// long-lived connections set no timeout and rely solely on the CancellationToken (Abort normalized into TransportException);
// the server must frame with chunked (our in-house gateway's Go net/http adds it automatically when Content-Length is absent).
using System;
using System.Collections.Generic;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using UnityEngine.Networking;

namespace Courier.Adapter
{
    public sealed class UnityWebRequestSseSource : ISseSource
    {
        public async Task<SseStreamConnection> ConnectAsync(SseStreamRequest request,
            CancellationToken cancellationToken)
        {
            var webRequest = new UnityWebRequest(request.Url, UnityWebRequest.kHttpVerbGET);
            var handler = new SseBufferHandler();
            webRequest.downloadHandler = handler;
            if (request.Headers != null)
            {
                foreach (var kv in request.Headers)
                {
                    webRequest.SetRequestHeader(kv.Key, kv.Value);
                }
            }

            UnityWebRequestAsyncOperation operation;
            using (cancellationToken.Register(() => webRequest.Abort()))
            {
                operation = webRequest.SendWebRequest();
                // Wait for the response headers (responseCode set) or failure; return once headers arrive, body reads incrementally.
                while (webRequest.responseCode == 0 && !operation.isDone)
                {
                    cancellationToken.ThrowIfCancellationRequested();
                    await Task.Yield().ConfigureAwait(false);
                }
            }
            if (webRequest.result == UnityWebRequest.Result.ConnectionError ||
                webRequest.result == UnityWebRequest.Result.DataProcessingError)
            {
                var message = webRequest.error ?? "sse connect failed";
                webRequest.Dispose();
                throw new TransportException(message, null);
            }
            _ = operation; // header wait loop consumed it; the connection side only checks webRequest.isDone
            return new SseWebRequestConnection(webRequest, handler);
        }
    }

    /// <summary>Incremental body buffer (written by ReceiveData on the main thread; the reader locks and splits lines on \n, multi-byte safe).</summary>
    sealed class SseBufferHandler : DownloadHandlerScript
    {
        readonly object _gate = new object();
        readonly List<byte> _buffer = new List<byte>();

        public string TryTakeLine()
        {
            lock (_gate)
            {
                var nl = _buffer.IndexOf((byte)'\n');
                if (nl < 0)
                {
                    return null;
                }
                var line = Encoding.UTF8.GetString(_buffer.GetRange(0, nl).ToArray());
                _buffer.RemoveRange(0, nl + 1);
                return line;
            }
        }

        protected override bool ReceiveData(byte[] data, int dataLength)
        {
            lock (_gate)
            {
                for (var i = 0; i < dataLength; i++)
                {
                    _buffer.Add(data[i]);
                }
            }
            return true;
        }
    }

    sealed class SseWebRequestConnection : SseStreamConnection
    {
        readonly UnityWebRequest _webRequest;
        readonly SseBufferHandler _handler;

        public SseWebRequestConnection(UnityWebRequest webRequest, SseBufferHandler handler)
        {
            _webRequest = webRequest;
            _handler = handler;
            StatusCode = (int)webRequest.responseCode;
            Headers = new Dictionary<string, string>();
            var raw = webRequest.GetResponseHeaders();
            if (raw != null)
            {
                foreach (var kv in raw)
                {
                    Headers[kv.Key.ToLowerInvariant()] = kv.Value; // normalize header keys to lowercase (contract transport)
                }
            }
        }

        public override async Task<string> ReadLineAsync(CancellationToken cancellationToken)
        {
            while (true)
            {
                cancellationToken.ThrowIfCancellationRequested();
                var line = _handler.TryTakeLine();
                if (line != null)
                {
                    return line;
                }
                if (_webRequest.isDone)
                {
                    if (_webRequest.result == UnityWebRequest.Result.Success)
                    {
                        return null; // end of stream (chunked terminator received / server closed the stream)
                    }
                    throw new TransportException(_webRequest.error ?? "sse stream broken", null);
                }
                await Task.Delay(50, cancellationToken).ConfigureAwait(false);
            }
        }

        public override void Dispose()
        {
            _webRequest.Dispose();
        }
    }
}
