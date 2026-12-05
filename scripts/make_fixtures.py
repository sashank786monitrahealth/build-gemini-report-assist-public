#!/usr/bin/env python3
"""Generates synthetic demo sessions in the same layout as the evidence archive."""
import csv, datetime as dt, io, math, pathlib, random
from PIL import Image, ImageDraw

ROOT = pathlib.Path(__file__).resolve().parent.parent / "internal/evidence/fixtures/monitoring-sessions"
IST = dt.timezone(dt.timedelta(hours=5, minutes=30))

def micros(s):
    t = dt.datetime.strptime(s, "%Y-%m-%d %H:%M:%S").replace(tzinfo=IST)
    return str(int(t.timestamp()) * 1_000_000)

SESSIONS = {
    ("DEMO-100245", "9000000000000001", "Demo Patient A", 54, "F"): [
        ("2026-06-08 08:32:05", "Racing heart while climbing stairs", "en", True),
        ("2026-06-08 20:34:12", "Heart beating fast after dinner", "en", True),
        ("2026-06-09 08:40:10", "Fluttering in chest", "en", False),  # strip deliberately missing
        ("2026-06-09 22:05:00", "Dizzy while standing up", "en", True),
    ],
    ("DEMO-100251", "9000000000000002", "Demo Patient B", 61, "M"): [
        ("2026-06-08 19:58:30", "Heart racing after a walk", "en", True),
        ("2026-06-10 14:12:45", "Tired after lunch", "en", True),
    ],
}

def strip(path, label, seed):
    rnd = random.Random(seed)
    img = Image.new("RGB", (900, 300), "#fff8f7")
    d = ImageDraw.Draw(img)
    for x in range(0, 900, 15):
        d.line([(x, 0), (x, 300)], fill="#f3d4d0" if x % 75 else "#e8b0aa")
    for y in range(0, 300, 15):
        d.line([(0, y), (900, y)], fill="#f3d4d0" if y % 75 else "#e8b0aa")
    for lead in range(3):
        base, pts, nxt = 60 + lead * 95, [], 20
        for x in range(900):
            if x > nxt + 25:
                nxt += rnd.randint(78, 86)
            o = x - nxt
            v = {-2: 6, -1: -4, 0: -38, 1: -44, 2: -20, 3: 12, 4: 5}.get(o // 2, 0)
            v += -6 * math.exp(-((o + 18) / 5) ** 2) - 9 * math.exp(-((o - 22) / 7) ** 2)
            pts.append((x, base + v + rnd.uniform(-0.8, 0.8)))
        d.line(pts, fill="#1c2430", width=2)
    d.rectangle([0, 0, 900, 22], fill="#1c2430")
    d.text((8, 5), f"SYNTHETIC DEMO WAVEFORM - NOT A REAL ECG - {label}", fill="white")
    img.save(path, optimize=True)

def pdf(path, title, lines):
    text = ["BT /F1 14 Tf 50 780 Td (%s) Tj ET" % title]
    for i, l in enumerate(lines):
        text.append("BT /F1 11 Tf 50 %d Td (%s) Tj ET" % (745 - 20 * i, l.replace("(", "[").replace(")", "]")))
    stream = "\n".join(text).encode()
    objs = [b"<< /Type /Catalog /Pages 2 0 R >>", b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
            b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
            b"<< /Length %d >>\nstream\n" % len(stream) + stream + b"\nendstream",
            b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"]
    out = io.BytesIO(); out.write(b"%PDF-1.4\n"); offs = []
    for i, o in enumerate(objs, 1):
        offs.append(out.tell()); out.write(b"%d 0 obj\n" % i + o + b"\nendobj\n")
    x = out.tell(); out.write(b"xref\n0 %d\n0000000000 65535 f \n" % (len(objs) + 1))
    for o in offs: out.write(b"%010d 00000 n \n" % o)
    out.write(b"trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n" % (len(objs) + 1, x))
    path.write_bytes(out.getvalue())

ROOT.mkdir(parents=True, exist_ok=True)
with open(ROOT / "monitoring-sessions.csv", "w", newline="") as f:
    w = csv.writer(f); w.writerow(["rental_id", "template_id", "name", "age", "gender"])
    for k in SESSIONS: w.writerow(k)
for (rid, tpl, name, *_), entries in SESSIONS.items():
    meta = ROOT / f"rent_{rid}/metadata"; rep = ROOT / f"rent_{rid}/reports"
    meta.mkdir(parents=True, exist_ok=True); rep.mkdir(parents=True, exist_ok=True)
    with open(meta / f"diary_{rid}_{tpl}.csv", "w", newline="") as f:
        w = csv.writer(f); w.writerow(["RowNumber", "symptom_id", "symptomInputType", "SymptomList", "highlightDuration", "LanguageCode"])
        for i, (t, words, lang, has) in enumerate(entries, 1):
            w.writerow([i, micros(t), "Diary", words, 30, lang])
            if has: strip(meta / f"strip_{tpl}-{micros(t)}.png", f"{rid} {t} IST", int(micros(t)))
        w.writerow([len(entries) + 1, micros("2026-06-09 03:00:00"), "Auto", "Automatic marker", 30, "en"])
    pdf(rep / f"report-{rid}-{tpl}.pdf", "SYNTHETIC DEMO REPORT - NOT A MEDICAL DOCUMENT",
        [f"Session {rid}, template {tpl}", name, "This file exists only to demonstrate source report linking.", "It contains no findings."])
print("fixtures written to", ROOT)
