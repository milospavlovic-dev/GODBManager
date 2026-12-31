// Writes ZIP files (for XLSX) without a library. The parts are compressed
// by the browser, piece by piece, so a large sheet is never one string.

const CRC = new Uint32Array(256);
for (let n = 0; n < 256; n++) {
  let c = n;
  for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
  CRC[n] = c >>> 0;
}

export function crc32(bytes, crc = 0) {
  let c = ~crc >>> 0;
  for (let i = 0; i < bytes.length; i++) c = CRC[(c ^ bytes[i]) & 255] ^ (c >>> 8);
  return ~c >>> 0;
}

const MAX = 0xffffffff; // without ZIP64

// zip makes a Blob of files [{ name, chunks }], where chunks is a sync or
// async iterable of strings. Throws RangeError when it would be over 4 GB.
export async function zip(files, type) {
  const enc = new TextEncoder();
  const out = [], central = [];
  let offset = 0;
  for (const { name, chunks } of files) {
    const stream = new CompressionStream('deflate-raw');
    const packed = new Response(stream.readable).blob();
    packed.catch(() => {}); // reported below, by the writer or by await
    const w = stream.writable.getWriter();
    let crc = 0, size = 0;
    for await (const s of chunks) {
      const b = enc.encode(s);
      crc = crc32(b, crc);
      size += b.length;
      if (size > MAX) { w.abort(); throw new RangeError('zip'); }
      await w.write(b);
    }
    await w.close();
    const data = await packed;
    const path = enc.encode(name);
    // Versions, flags, method (deflate), time and date (1980-01-01), sizes.
    const common = new DataView(new ArrayBuffer(26));
    common.setUint16(0, 20, true);
    common.setUint16(4, 8, true);
    common.setUint16(8, 0x21, true);
    common.setUint32(10, crc, true);
    common.setUint32(14, data.size, true);
    common.setUint32(18, size, true);
    common.setUint16(22, path.length, true);
    out.push(sig(0x04034b50), common.buffer, path, data);
    const tail = new DataView(new ArrayBuffer(14));
    tail.setUint32(10, offset, true);
    central.push(sig(0x02014b50), new Uint8Array([20, 0]), common.buffer, tail.buffer, path);
    offset += 30 + path.length + data.size;
    if (offset > MAX) throw new RangeError('zip');
  }
  const dir = new Blob(central);
  const end = new DataView(new ArrayBuffer(22));
  end.setUint32(0, 0x06054b50, true);
  end.setUint16(8, files.length, true);
  end.setUint16(10, files.length, true);
  end.setUint32(12, dir.size, true);
  end.setUint32(16, offset, true);
  return new Blob([...out, dir, end.buffer], { type });
}

function sig(n) {
  const v = new DataView(new ArrayBuffer(4));
  v.setUint32(0, n, true);
  return v.buffer;
}
