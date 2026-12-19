// Minimal pure-TS stored (uncompressed) ZIP encoder returning base64 for Lambda Layers.
const CRC_TABLE = (() => {
  const tbl = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let j = 0; j < 8; j++) {
      c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    tbl[i] = c >>> 0;
  }
  return tbl;
})();

function crc32(data: Uint8Array): number {
  let c = 0xffffffff;
  for (let i = 0; i < data.length; i++) {
    c = CRC_TABLE[(c ^ data[i]) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

export function buildSingleFileZipBase64(filename: string, content: string): string {
  const enc = new TextEncoder();
  const nameBytes = enc.encode(filename);
  const dataBytes = enc.encode(content);
  const crc = crc32(dataBytes);
  const size = dataBytes.length;

  const localLen = 30 + nameBytes.length + size;
  const centralLen = 46 + nameBytes.length;
  const totalLen = localLen + centralLen + 22;
  const buf = new Uint8Array(totalLen);
  const dv = new DataView(buf.buffer);

  // Local file header
  let o = 0;
  dv.setUint32(o, 0x04034b50, true); o += 4;
  dv.setUint16(o, 20, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2; // store
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint32(o, crc, true); o += 4;
  dv.setUint32(o, size, true); o += 4;
  dv.setUint32(o, size, true); o += 4;
  dv.setUint16(o, nameBytes.length, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  buf.set(nameBytes, o); o += nameBytes.length;
  buf.set(dataBytes, o); o += size;

  // Central directory header
  const cdOffset = o;
  dv.setUint32(o, 0x02014b50, true); o += 4;
  dv.setUint16(o, 20, true); o += 2;
  dv.setUint16(o, 20, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint32(o, crc, true); o += 4;
  dv.setUint32(o, size, true); o += 4;
  dv.setUint32(o, size, true); o += 4;
  dv.setUint16(o, nameBytes.length, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint32(o, 0, true); o += 4;
  dv.setUint32(o, 0, true); o += 4;
  buf.set(nameBytes, o); o += nameBytes.length;

  // End of central directory
  dv.setUint32(o, 0x06054b50, true); o += 4;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 0, true); o += 2;
  dv.setUint16(o, 1, true); o += 2;
  dv.setUint16(o, 1, true); o += 2;
  dv.setUint32(o, centralLen, true); o += 4;
  dv.setUint32(o, cdOffset, true); o += 4;
  dv.setUint16(o, 0, true);

  let binary = "";
  for (let i = 0; i < buf.length; i++) {
    binary += String.fromCharCode(buf[i]);
  }
  return btoa(binary);
}
