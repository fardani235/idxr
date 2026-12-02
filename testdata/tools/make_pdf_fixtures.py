#!/usr/bin/env python3
"""Writes the two PDF fixtures used by the tests.

paper.pdf  three pages of real text, one known sentence per page.
scan.pdf   one page holding only an image, so it has no text layer.

Usage: python3 testdata/tools/make_pdf_fixtures.py testdata/notes
"""
import sys
import zlib


def build(objects):
    out = bytearray(b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
    offsets = []
    for number, body in enumerate(objects, start=1):
        offsets.append(len(out))
        out += b"%d 0 obj\n" % number + body + b"\nendobj\n"
    xref = len(out)
    out += b"xref\n0 %d\n" % (len(objects) + 1)
    out += b"0000000000 65535 f \n"
    for off in offsets:
        out += b"%010d 00000 n \n" % off
    out += b"trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n" % (len(objects) + 1, xref)
    return bytes(out)


def stream(data, extra=b""):
    return b"<< /Length %d %s>>\nstream\n" % (len(data), extra) + data + b"\nendstream"


def text_pdf(pages):
    count = len(pages)
    kids = b" ".join(b"%d 0 R" % (4 + 2 * i) for i in range(count))
    objects = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [%s] /Count %d >>" % (kids, count),
        b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
    ]
    for i, lines in enumerate(pages):
        ops = [b"BT /F1 11 Tf 72 720 Td 14 TL"]
        for line in lines:
            escaped = line.replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")
            ops.append(b"(%s) Tj T*" % escaped.encode("latin-1"))
        ops.append(b"ET")
        objects.append(
            b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "
            b"/Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>" % (5 + 2 * i)
        )
        objects.append(stream(b"\n".join(ops)))
    return build(objects)


def image_pdf():
    pixels = bytes((x * 16 + y * 8) % 256 for y in range(16) for x in range(16))
    image = zlib.compress(pixels)
    objects = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "
        b"/Resources << /XObject << /Im1 4 0 R >> >> /Contents 5 0 R >>",
        stream(image, b"/Type /XObject /Subtype /Image /Width 16 /Height 16 "
                      b"/ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode "),
        stream(b"q 400 0 0 400 106 196 cm /Im1 Do Q"),
    ]
    return build(objects)


PAGES = [
    [
        "Retrieval Notes for Small Corpora",
        "",
        "This paper studies how a personal collection of notes can be searched",
        "without a server. The first page introduces the problem and the terms.",
        "A corpus is small when it holds fewer than fifty thousand passages.",
    ],
    [
        "Method",
        "",
        "Reciprocal rank fusion merges a keyword ranking with a vector ranking.",
        "The fusion constant is sixty, which needs no score calibration.",
        "Each passage keeps its page number so a reader can verify the claim.",
    ],
    [
        "Results",
        "",
        "Quantized vectors lose less than one percent recall on prose.",
        "The zeppelin benchmark finished in nine milliseconds on a laptop.",
        "A linear scan stays faster than an index below one million passages.",
    ],
]

if __name__ == "__main__":
    target = sys.argv[1]
    with open(target + "/paper.pdf", "wb") as f:
        f.write(text_pdf(PAGES))
    with open(target + "/scan.pdf", "wb") as f:
        f.write(image_pdf())
