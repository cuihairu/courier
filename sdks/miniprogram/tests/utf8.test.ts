// L2 Core unit tests (zero dependencies, node:test): incremental UTF-8 decoding -- multi-byte across blocks never tears,
// illegal input degrades safely (U+FFFD), and end-of-stream truncation flushes.
// Run: node --test tests/utf8.test.ts
import assert from "node:assert/strict";
import { test } from "node:test";
import { IncrementalUtf8Decoder } from "../src/core/utf8.ts";

/** Chunk-decode at the given split points and join the result back. */
function decodeSplit(bytes: Uint8Array, splits: number[]): string {
  const decoder = new IncrementalUtf8Decoder();
  let out = "";
  let start = 0;
  for (const at of splits) {
    out += decoder.decode(bytes.subarray(start, at));
    start = at;
  }
  out += decoder.decode(bytes.subarray(start));
  out += decoder.end();
  return out;
}

test("utf8 ascii and multibyte roundtrip", () => {
  const samples = [
    "hello",
    "公告已发布",
    "emoji 🎮🎉 tail",
    "mixed 中英 🎮 混排",
    "\u0000 control \u007F del",
  ];
  const encoder = new TextEncoder();
  for (const sample of samples) {
    const bytes = encoder.encode(sample);
    assert.equal(decodeSplit(bytes, []), sample);
    assert.equal(decodeSplit(bytes, [1, 2, 3, bytes.length - 1]), sample);
  }
});

test("utf8 every split point preserves multibyte", () => {
  const sample = "A中🎮B";
  const bytes = new TextEncoder().encode(sample);
  for (let at = 1; at < bytes.length; at++) {
    assert.equal(decodeSplit(bytes, [at]), sample, `split at ${at}`);
  }
});

test("utf8 byte-by-byte equals whole", () => {
  const sample = "推送中💀done";
  const bytes = new TextEncoder().encode(sample);
  const splits = Array.from({ length: bytes.length - 1 }, (_, i) => i + 1);
  assert.equal(decodeSplit(bytes, splits), sample);
});

test("utf8 orphan continuation and broken sequence degrade to U+FFFD", () => {
  // 0x80 lone continuation byte
  assert.equal(decodeSplit(new Uint8Array([0x80]), []), "�");
  // the U+4E2D (E4 B8 AD) sequence interrupted by ASCII: FFF D + "A"
  assert.equal(decodeSplit(new Uint8Array([0xe4, 0x41]), []), "�A");
});

test("utf8 overlong, surrogate, out-of-range reject", () => {
  // overlong encoding 0xC0 0x80 (two-byte form of U+0000): illegal start + lone continuation byte
  assert.equal(decodeSplit(new Uint8Array([0xc0, 0x80]), []), "��");
  // three-byte form of surrogate U+D800, ED A0 80: well-formed shape but the code point is rejected
  assert.equal(decodeSplit(new Uint8Array([0xed, 0xa0, 0x80]), []), "�");
  // out of range 0xF5 0x80 0x80 0x80: illegal start + three lone continuation bytes
  assert.equal(decodeSplit(new Uint8Array([0xf5, 0x80, 0x80, 0x80]), []), "����");
});

test("utf8 truncated tail flushed as U+FFFD", () => {
  const decoder = new IncrementalUtf8Decoder();
  assert.equal(decoder.decode(new Uint8Array([0xe4, 0xb8])), ""); // the first two bytes of U+4E2D
  assert.equal(decoder.end(), "�"); // truncated at end of stream
  const clean = new IncrementalUtf8Decoder();
  clean.decode(new TextEncoder().encode("ok"));
  assert.equal(clean.end(), ""); // complete input leaves no residue
});

test("utf8 emoji split across three chunks", () => {
  const decoder = new IncrementalUtf8Decoder();
  const bytes = new TextEncoder().encode("🎮"); // F0 9F 8E AE
  let out = "";
  out += decoder.decode(bytes.subarray(0, 1));
  out += decoder.decode(bytes.subarray(1, 3));
  out += decoder.decode(bytes.subarray(3));
  out += decoder.end();
  assert.equal(out, "🎮");
});

test("utf8 2 字节完整解码与 3 字节超长/代理区拒绝", () => {
  // 2 bytes (é): single chunk and cross-chunk, covering the two-byte codePoint branch
  const single = new IncrementalUtf8Decoder();
  assert.equal(single.decode(new Uint8Array([0xC3, 0xA9])), "é");
  assert.equal(decodeSplit(new Uint8Array([0xC3, 0xA9]), [1]), "é");

  // 3-byte overlong encodings (< U+0800) and the surrogate range (U+D800..U+DFFF) both degrade to U+FFFD
  const overlong = new IncrementalUtf8Decoder();
  assert.equal(overlong.decode(new Uint8Array([0xE0, 0x80, 0x80])), "�");
  const surrogate = new IncrementalUtf8Decoder();
  assert.equal(surrogate.decode(new Uint8Array([0xED, 0xA0, 0x80])), "�");
});

test("utf8 4 字节超长与越界码点降级 U+FFFD", () => {
  // F0 80 80 80: well-formed shape but < U+10000 (overlong); the code-point check rejects it
  const overlong = new IncrementalUtf8Decoder();
  assert.equal(overlong.decode(new Uint8Array([0xF0, 0x80, 0x80, 0x80])), "�");
  // F4 90 80 80: U+110000 out of range (> U+10FFFF)
  const beyond = new IncrementalUtf8Decoder();
  assert.equal(beyond.decode(new Uint8Array([0xF4, 0x90, 0x80, 0x80])), "�");
  // feeding across chunks gives the same result (the 4-byte check always goes through codePoint() at the settle point)
  assert.equal(decodeSplit(new Uint8Array([0xF4, 0x90, 0x80, 0x80]), [1]), "�");
});
