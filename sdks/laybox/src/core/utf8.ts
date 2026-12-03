// L2 Core: incremental UTF-8 decoding (pure logic, platform-agnostic).
// Purpose: platform runtimes without TextDecoder (WeChat minigame/miniprogram, LayaAir JSB, etc.)
// feed bytes chunk by chunk, keeping multibyte sequences intact across chunks — WeChat's wx.request
// enableChunked onChunkReceived delivers ArrayBuffers, so chunk boundaries can land on any byte.
// Environments with TextDecoder (Node / Cocos web) use the native implementation; see the notes in
// core/transport.ts and core/sseStream.ts.
// Semantics: shape-level validation (leading/continuation bytes, length); overlong encodings and surrogate/out-of-range code points become U+FFFD. Gateway JSON is always valid UTF-8 — degrade safely on malformed input, never throw.

/** Incremental UTF-8 decoder: decode(chunk) feeds one chunk, end() flushes the trailing remainder. */
export class IncrementalUtf8Decoder {
  private pending: number[] = [];

  /** Feeds a chunk of bytes and returns the string that can be determined so far; incomplete sequences wait for the next chunk. */
  decode(chunk: Uint8Array): string {
    let out = "";
    for (const byte of chunk) {
      out += this.pushByte(byte);
    }
    return out;
  }

  /** Flush: leftover incomplete sequences are treated as truncated (U+FFFD); end-of-stream remnants must not be silently dropped. */
  end(): string {
    if (this.pending.length === 0) {
      return "";
    }
    this.pending = [];
    return "�";
  }

  private pushByte(byte: number): string {
    if (this.pending.length === 0) {
      if (byte < 0x80) {
        return String.fromCharCode(byte); // ASCII passthrough
      }
      if ((byte & 0xE0) === 0xC0) {
        if (byte < 0xC2) {
          return "�"; // 0xC0/0xC1 = overlong encoding
        }
        this.pending.push(byte); // 2-byte sequence
        return "";
      }
      if ((byte & 0xF0) === 0xE0) {
        this.pending.push(byte); // 3-byte sequence
        return "";
      }
      if ((byte & 0xF8) === 0xF0) {
        if (byte > 0xF4) {
          return "�"; // > U+10FFFF
        }
        this.pending.push(byte); // 4-byte sequence
        return "";
      }
      return "�"; // orphan continuation byte or illegal leading byte
    }
    if ((byte & 0xC0) !== 0x80) {
      this.pending = []; // missing continuation byte: the sequence is voided, the current byte starts over
      return "�" + this.pushByte(byte);
    }
    this.pending.push(byte);
    const expected = this.pending[0] >= 0xF0 ? 4 : this.pending[0] >= 0xE0 ? 3 : 2;
    if (this.pending.length < expected) {
      return "";
    }
    const codePoint = this.codePoint();
    this.pending = [];
    return codePoint === null ? "�" : codePointToString(codePoint);
  }

  private codePoint(): number | null {
    if (this.pending.length === 2) {
      const codePoint = ((this.pending[0] & 0x1F) << 6) | (this.pending[1] & 0x3F);
      return codePoint >= 0x80 ? codePoint : null; // excludes overlong encodings
    }
    if (this.pending.length === 3) {
      const codePoint = ((this.pending[0] & 0x0F) << 12) | ((this.pending[1] & 0x3F) << 6)
        | (this.pending[2] & 0x3F);
      if (codePoint < 0x800) {
        return null; // excludes overlong encodings
      }
      return codePoint >= 0xD800 && codePoint <= 0xDFFF ? null : codePoint; // UTF-8 never encodes the surrogate range
    }
    const codePoint = ((this.pending[0] & 0x07) << 18) | ((this.pending[1] & 0x3F) << 12)
      | ((this.pending[2] & 0x3F) << 6) | (this.pending[3] & 0x3F);
    return codePoint < 0x10000 || codePoint > 0x10FFFF ? null : codePoint;
  }
}

function codePointToString(codePoint: number): string {
  if (codePoint <= 0xFFFF) {
    return String.fromCharCode(codePoint);
  }
  const offset = codePoint - 0x10000;
  return String.fromCharCode(0xD800 + (offset >> 10), 0xDC00 + (offset & 0x3FF));
}
