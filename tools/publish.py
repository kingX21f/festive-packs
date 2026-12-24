"""Build a new version of the Echo VR Christmas Lobby add-on.

  python tools/publish.py                      # auto-find your EchoVRCE install, build, write latest.json
  python tools/publish.py --game "C:\\...\\ready-at-dawn-echo-arena"
  python tools/publish.py --gh                 # also create the GitHub release and push latest.json (needs gh + git)
  python tools/publish.py --local              # test build: URLs point at the local release folder

What it does
  1. Reads addon/content.json and your pictures in addon/art.
  2. Reads EchoVRCE's own lobby posters from your game (bin/win10/asset_patches/posters) - the Christmas
     versions must match their size/format exactly, and decorated slides are built from them.
  3. Builds every screen, compares with the last published version (latest.json), and puts only the
     changed files in release/v<version>/ as .gz files.
  4. Writes the new latest.json. Installed copies check that file every hour and download what changed.
"""
import argparse
import datetime
import glob
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
sys.path.insert(0, HERE)

import numpy as np  # noqa: E402
from PIL import Image  # noqa: E402

from evrtheme import astc, dds, xmas  # noqa: E402

FRAME_BOX = (0.016, 0.03, 0.87, 0.97)
SCHEMA = 1

# Echo VR on Quest keeps these screens as ASTC textures inside its data (no patch folder there).
# The game's own are 8x8 ASTC, which gets blurry and blocky from a distance; ours are 4x4 (4x the detail)
# with a full set of mip levels, and the app updates the game's texture info to match.
# "orig_size" = the game's own texture data size, so the app only swaps the texture it expects.
QUEST = {
    "manifest": "48037dc70b0ecab2",
    "type": "489bb35d53ca50e9",       # texture data
    "meta_type": "e2efe7289d5985b8",  # texture info (size, format, mip levels)
    "slots": {
        "news.dds": {"name": "4bc2590a55dc5b9e", "width": 2048, "height": 1024, "block": 4, "mips": 12,
                     "orig_size": 699104},
        "poster_a.dds": {"name": "2dfe2e7610506f03", "width": 1024, "height": 1024, "block": 4, "mips": 11,
                         "orig_size": 349568},
        "poster_b.dds": {"name": "3fa6d25bc24a7b01", "width": 4096, "height": 2048, "block": 4, "mips": 13,
                         "orig_size": 8388608},
    },
}
ASTC_ENCODER = 2  # bump when astc.py's output changes, so Quest files get rebuilt
# Slideshows on Quest: the app re-makes the PC slideshow files (EchoVRCE's posters with lights + snow, already
# published for PC) in the Quest's format when it installs, so the Quest shows the same slides as the PC.
# Slots that are empty on PC, or a PC file that doesn't fit, get lights + snow laid over the headset's own
# slide instead (only our decoration is published for that). "keep" = slides left alone in that case
# (30-33 are the banners in the staging area, 34 is empty).
# The slideshows are big (44 slides), so they go from the game's 8x8 to 6x6 ASTC ("out_block"), about
# 1.8x the memory instead of 4x, still much cleaner from a distance.
QUEST_DECORATE = {
    "poster_c.dds": {"name": "a240a2bc051b2f23", "width": 4096, "height": 2048, "block": 8, "mips": 13,
                     "slices": 7, "size": 19573792, "from_pc": True, "out_block": 6, "out_format": 82},
    "poster_d.dds": {"name": "a240a4bc051b2f23", "width": 2048, "height": 1024, "block": 8, "mips": 12,
                     "slices": 37, "size": 25866848, "keep": [30, 31, 32, 33, 34], "from_pc": True,
                     "out_block": 6, "out_format": 82},
}
QUEST_OVERLAYS = 3  # different snow drifts; slide i uses overlay i % 3


def sha256(b):
    return hashlib.sha256(b).hexdigest()


def find_game():
    """Return EchoVRCE game roots (folders holding bin/win10/asset_patches/posters)."""
    roots = []
    pats = []
    for drive in "CDEFGHIJ":
        for base in (r"Program Files\Meta Horizon\Software\Software", r"Program Files\Oculus\Software\Software",
                     r"Meta Horizon\Software\Software", r"Oculus\Software\Software", r"OculusApps\Software",
                     r"Games", ""):
            r = os.path.join(f"{drive}:\\", base, "ready-at-dawn-echo-arena")
            pats += [r, os.path.join(r, "bin", "win10", "*", "ready-at-dawn-echo-arena")]
            if base:  # the Echo VR launcher's own copies sit beside Meta's (...\Software\Software\pc-latest\...)
                pats.append(os.path.join(f"{drive}:\\", base, "*", "ready-at-dawn-echo-arena"))
    for p in pats:
        for r in glob.glob(p):
            if os.path.isdir(os.path.join(r, "bin", "win10", "asset_patches", "posters")):
                roots.append(r)
    # prefer launcher-managed nested installs (what EchoVRCE actually runs), then most recently used
    def score(r):
        log = os.path.join(r, "bin", "win10", "logs", "nevr-boot.jsonl")
        return (os.path.getmtime(log) if os.path.exists(log) else 0, len(r))
    return sorted(set(roots), key=score, reverse=True)


def load_img(path, size):
    im = Image.open(path).convert("RGBA")
    return np.asarray(im.resize(size, Image.Resampling.LANCZOS))


def framed(orig, art_path, w, h):
    x0, y0, x1, y1 = (int(FRAME_BOX[0] * w), int(FRAME_BOX[1] * h), int(FRAME_BOX[2] * w), int(FRAME_BOX[3] * h))
    new = orig.copy()
    new[y0:y1, x0:x1] = load_img(art_path, (x1 - x0, y1 - y0))
    return new


def make_preview(rgba):
    """Small JPEG of one screen for the installer window."""
    im = Image.fromarray(np.ascontiguousarray(rgba, dtype=np.uint8), "RGBA")
    bg = Image.new("RGBA", im.size, (14, 24, 33, 255))
    im = Image.alpha_composite(bg, im).convert("RGB")
    im.thumbnail((960, 480), Image.Resampling.LANCZOS)
    out = io.BytesIO()
    im.save(out, "JPEG", quality=84, optimize=True, progressive=True)
    return out.getvalue()


def build_slot(base, spec, addon_dir, log):
    """-> (bytes, base_check, preview_jpeg, picture) or (None, None, None, None) for mode keep.
    picture is the finished RGBA screen when the texture holds a single picture (used for Quest)."""
    mode = spec.get("mode", "keep")
    if mode == "keep":
        return None, None, None, None
    info = dds.parse_dds(base)
    if info.fmt not in dds.ENCODABLE or info.cubemap or info.depth > 1:
        raise ValueError(f"unsupported texture {info}")
    per = dds.chain_size(info.fmt, info.width, info.height, info.mips)
    if info.data_offset + per * info.array_size != len(base):
        raise ValueError("texture size doesn't match its header")
    w, h = info.width, info.height
    out = bytearray(base[:info.data_offset])
    replace = {int(k): v for k, v in spec.get("replace_slides", {}).items()}
    preview = None
    for i in range(info.array_size):
        off = info.data_offset + i * per
        orig = dds.decode_level(base[off:off + dds.level_size(info.fmt, w, h)], w, h, info.fmt)
        if mode == "image":
            new = load_img(os.path.join(addon_dir, spec["image"]), (w, h))
        elif mode == "framed":
            new = framed(orig, os.path.join(addon_dir, spec["image"]), w, h)
        elif mode == "decorate":
            if i in replace:
                new = xmas.festive_frame(framed(orig, os.path.join(addon_dir, replace[i]), w, h), FRAME_BOX, seed=i)
            elif orig[..., 3].mean() < 250:
                out += base[off:off + per]          # overlay/mask layer: keep byte-for-byte
                continue
            else:
                new = xmas.festive_frame(orig, FRAME_BOX, seed=i)
        else:
            raise ValueError(f"unknown mode {mode}")
        detail = float(np.asarray(new[..., :3], dtype=np.float32).std())
        if preview is None or detail > preview[0]:  # show the busiest slide, not an empty one
            preview = (detail, new)
        out += dds.encode_chain(np.ascontiguousarray(new, dtype=np.uint8), info.fmt, info.mips)
        if info.array_size > 1:
            log(f"    slide {i + 1}/{info.array_size}")
    if len(out) != len(base):
        raise ValueError("built texture size differs from EchoVRCE's")
    # what the installer must find on a player's PC before using this file
    if mode == "image":
        check = {"size": len(base), "header_sha256": sha256(base[:info.data_offset])}
    else:  # framed/decorate reuse EchoVRCE's pixels -> needs their exact file
        check = {"size": len(base), "sha256": sha256(base)}
    picture = preview[1] if (preview and info.array_size == 1) else None
    return bytes(out), check, (make_preview(preview[1]) if preview else None), picture


def build_quest(slot, picture, label, prev_entry, here, force, rel_dir, asset_url):
    """Quest ASTC version of one screen -> (entry, uploaded_file_or_None)."""
    spec = QUEST["slots"][slot]
    key = sha256(np.ascontiguousarray(picture, dtype=np.uint8).tobytes() +
                 json.dumps(spec, sort_keys=True).encode() + b"astc%d" % ASTC_ENCODER)
    if prev_entry and prev_entry.get("src") == key and prev_entry["url"].startswith(here) and not force:
        return dict(prev_entry, label=label), None
    b = spec["block"]
    data, _ = astc.encode_texture(picture, spec["width"], spec["height"], b, b, spec["mips"])
    gz = gzip.compress(data, 6, mtime=0)
    gz_name = "quest_" + slot.rsplit(".", 1)[0] + ".astc.gz"
    open(os.path.join(rel_dir, gz_name), "wb").write(gz)
    entry = {"slot": slot, "label": label, "name": spec["name"], "sha256": sha256(data), "size": len(data),
             "gz_sha256": sha256(gz), "gz_size": len(gz), "url": asset_url(gz_name), "base": {"size": spec["orig_size"]},
             "meta": {"width": spec["width"], "height": spec["height"], "mips": spec["mips"], "slices": 1,
                      "format": astc.FORMAT_CODE[(b, b)]},
             "src": key}
    return entry, gz_name


def build_overlays(prev, here, force, rel_dir, asset_url):
    """Lights + snow pictures for the Quest slideshows -> (entries, new_file_names)."""
    entries, new = [], []
    prev = {e["slot"]: e for e in prev or []}
    for k in range(QUEST_OVERLAYS):
        slot = f"overlay_{k}.png"
        ov = xmas.festive_overlay(4096, 2048, FRAME_BOX, seed=k)
        key = sha256(np.asarray(ov).tobytes() + b"overlay1")
        old = prev.get(slot)
        if old and old.get("src") == key and old["url"].startswith(here) and not force:
            entries.append(old)
            continue
        buf = io.BytesIO()
        ov.save(buf, "PNG", optimize=True)
        data = buf.getvalue()
        gz = gzip.compress(data, 6, mtime=0)
        name = f"quest_{slot}.gz"
        open(os.path.join(rel_dir, name), "wb").write(gz)
        entries.append({"slot": slot, "label": "Christmas lights", "sha256": sha256(data), "size": len(data),
                        "gz_sha256": sha256(gz), "gz_size": len(gz), "url": asset_url(name), "src": key})
        new.append(name)
    return entries, new


def next_version(prev):
    today = datetime.date.today()
    v = f"{today.year}.{today.month}.{today.day}"
    if prev and (prev == v or prev.startswith(v + ".")):
        n = int(prev.split(".")[3]) + 1 if prev.count(".") == 3 else 1
        v = f"{v}.{n}"
    return v


MARKER = b"@@ECL-UPDATE-URL@@"
SLOT = 256


def stamp_installer(exe_bytes, url):
    """Write the update address into the installer (fixed-size slot, so nothing else moves)."""
    if len(url.encode()) > SLOT or "#" in url:
        raise ValueError("update address too long")
    i = exe_bytes.find(MARKER + b"#" * SLOT)
    if i < 0:
        raise ValueError("dist/EchoChristmasLobby.exe has no address slot (use the unmodified build)")
    j = i + len(MARKER)
    return exe_bytes[:j] + url.encode().ljust(SLOT, b"#") + exe_bytes[j + SLOT:]


REPO_RE = re.compile(r"^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$")


def ask_repo(content, content_path):
    print("Which GitHub repo should the add-on live in?")
    while True:
        user = input("  Your GitHub username: ").strip().strip("=@/ ")
        repo = input("  Repo name [echo-christmas-lobby]: ").strip() or "echo-christmas-lobby"
        repo = re.sub(r"\s+", "-", repo)  # GitHub turns spaces into dashes
        if REPO_RE.match(f"{user}/{repo}"):
            break
        print("  GitHub names can only use letters, numbers and dashes (repo names also . and _). Try again.")
    content["github"] = f"{user}/{repo}"
    raw = open(content_path, encoding="utf-8").read()
    old = json.loads(raw).get("github", "")
    raw = raw.replace(f'"github": "{old}"', f'"github": "{content["github"]}"', 1)
    open(content_path, "w", encoding="utf-8", newline="\n").write(raw)
    print(f"  saved {content['github']} in addon/content.json\n")


class Tee:
    """Everything publish prints also goes to publish.log (handy when something goes wrong)."""
    def __init__(self, *streams):
        self.streams = streams

    def write(self, s):
        for st in self.streams:
            st.write(s)
            st.flush()

    def flush(self):
        for st in self.streams:
            st.flush()


def run(cmd, check=True):
    print("  > " + " ".join(cmd))
    r = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace")
    out = (r.stdout + r.stderr).strip()
    if out:
        print("    " + out.replace("\n", "\n    "))
    if check and r.returncode != 0:
        sys.exit(f"\nThat step failed (exit code {r.returncode}). Nothing was published; fix the problem above and run publish again.")
    return r


def gh_check(owner_repo):
    """Make sure gh is ready and the repo belongs to the signed-in account. Returns the repo to use."""
    if shutil.which("gh") is None:
        sys.exit("GitHub CLI (gh) isn't installed. Install it (winget install GitHub.cli), run 'gh auth login', "
                 "then run publish again - the build is kept, nothing is lost.")
    if subprocess.run(["gh", "auth", "status"], capture_output=True).returncode != 0:
        sys.exit("Sign in to GitHub first: gh auth login   (then run publish again)")
    who = subprocess.run(["gh", "api", "user", "--jq", ".login"], capture_output=True, text=True).stdout.strip()
    if who and owner_repo.split("/")[0].lower() != who.lower():
        owner = owner_repo.split("/")[0]
        owner_ok = subprocess.run(["gh", "api", f"users/{owner}"], capture_output=True).returncode == 0
        print(f"You're signed in to GitHub as {who}, but addon/content.json says {owner_repo}.")
        fix = f"{who}/{owner_repo.split('/')[1]}"
        if not owner_ok or input(f"  Publish to {fix} instead? [Y/n] ").strip().lower() in ("", "y", "yes"):
            if not owner_ok:
                print(f"  There's no GitHub account called {owner}, so using {fix}.")
            set_repo(fix)
            return fix
    return owner_repo


def set_repo(owner_repo):
    path = os.path.join(ROOT, "addon", "content.json")
    raw = open(path, encoding="utf-8").read()
    old = json.loads(raw).get("github", "")
    open(path, "w", encoding="utf-8", newline="\n").write(raw.replace(f'"github": "{old}"', f'"github": "{owner_repo}"', 1))
    print(f"  saved {owner_repo} in addon/content.json")


def ensure_repo(repo, description):
    if subprocess.run(["gh", "repo", "view", repo], capture_output=True).returncode != 0:
        print(f"Creating public repo {repo} (friends need it public to download)...")
        run(["gh", "repo", "create", repo, "--public", "--add-readme",  # a release needs at least one commit
             "--description", description])


def release_exists(repo, tag):
    return subprocess.run(["gh", "release", "view", tag, "--repo", repo], capture_output=True).returncode == 0


def publish_app(owner_repo, tag, exe_path, name):
    """The main repo's release holds only EchoChristmasLobby.exe."""
    ensure_repo(owner_repo, "Christmas lobby screens for Echo VR. Download EchoChristmasLobby.exe from Releases.")
    if release_exists(owner_repo, tag):
        run(["gh", "release", "upload", tag, exe_path, "--repo", owner_repo, "--clobber"])
        run(["gh", "release", "edit", tag, "--repo", owner_repo, "--latest"])
    else:
        run(["gh", "release", "create", tag, exe_path, "--repo", owner_repo, "--title", name, "--latest",
             "--notes", "Download **EchoChristmasLobby.exe** below and run it. It finds Echo VR, puts in the "
                        "Christmas lobby screens and keeps them up to date by itself."])


def tidy_old_releases(owner_repo, keep_tag):
    """Offer to remove older releases in the main repo, so its release page only shows the current app."""
    if not keep_tag or not release_exists(owner_repo, keep_tag):
        return
    r = subprocess.run(["gh", "release", "list", "--repo", owner_repo, "--limit", "50", "--json", "tagName"],
                       capture_output=True, text=True)
    try:
        tags = [x["tagName"] for x in json.loads(r.stdout or "[]")]
    except ValueError:
        return
    for tag in tags:
        if tag == keep_tag:
            continue
        a = subprocess.run(["gh", "release", "view", tag, "--repo", owner_repo, "--json", "assets", "--jq", ".assets[].name"],
                           capture_output=True, text=True)
        names = a.stdout.split()
        if any(n.endswith((".gz", ".jpg")) or n == "latest.json" for n in names):
            q = f"Remove the old release {tag} from {owner_repo}? It still lists the screen files. [Y/n] "
        else:
            q = f"Remove the older app release {tag} from {owner_repo}? (The new one replaces it.) [Y/n] "
        if input(q).strip().lower() in ("", "y", "yes"):
            run(["gh", "release", "delete", tag, "--repo", owner_repo, "--yes", "--cleanup-tag"], check=False)


def push_source(owner_repo, message):
    """Puts this project (code, art, Quest scripts, README) in the main repo, so its page shows the how-to."""
    if shutil.which("git") is None:
        sys.exit("\nPublishing needs Git. Install it with: winget install Git.Git")
    url = os.environ.get("ECL_GIT_URL") or f"https://github.com/{owner_repo}.git"

    def git(*args, check=True):
        return run(["git", "-C", ROOT, *args], check=check)

    def ok(*args):
        return subprocess.run(["git", "-C", ROOT, *args], capture_output=True).returncode == 0

    print(f"\nUpdating the code and how-to page in {owner_repo}...")
    run(["gh", "auth", "setup-git"], check=False)  # git signs in with your GitHub account
    gitdir = os.path.join(ROOT, ".git")
    # a combine that got stuck last time: step out of it but keep every file exactly as it is now
    if os.path.isdir(os.path.join(gitdir, "rebase-merge")) or os.path.isdir(os.path.join(gitdir, "rebase-apply")):
        if not ok("rebase", "--quit"):
            git("rebase", "--abort", check=False)
    if os.path.exists(os.path.join(gitdir, "MERGE_HEAD")):
        if not ok("merge", "--quit"):
            git("merge", "--abort", check=False)
    if os.path.isdir(gitdir) and not ok("symbolic-ref", "-q", "HEAD"):
        git("checkout", "-q", "-B", "main")  # back on the main branch, files untouched
    if not os.path.isdir(gitdir):
        git("init", "-q")
        git("symbolic-ref", "HEAD", "refs/heads/main")
    if not ok("remote", "set-url", "origin", url):
        git("remote", "add", "origin", url)
    if not ok("config", "user.email"):
        who = subprocess.run(["gh", "api", "user", "--jq", ".login"], capture_output=True, text=True).stdout.strip() or "echo-vr"
        git("config", "user.name", who)
        git("config", "user.email", f"{who}@users.noreply.github.com")
    git("fetch", "-q", "origin", check=False)
    # files left half-combined (with <<<<<<< marks) get the GitHub website's version
    listed = subprocess.run(["git", "-C", ROOT, "ls-files"], capture_output=True, text=True).stdout.splitlines()
    for f in listed:
        if not f.endswith((".md", ".py", ".go", ".bat", ".json", ".txt", ".rc", ".manifest")):
            continue
        try:
            text = open(os.path.join(ROOT, f), encoding="utf-8", errors="replace").read()
        except OSError:
            continue
        if re.search(r"^<{7} ", text, re.M) and re.search(r"^>{7} ", text, re.M) and ok("cat-file", "-e", f"origin/main:{f}"):
            print(f"  {f} had leftover conflict marks - using the version from GitHub")
            git("checkout", "origin/main", "--", f)
    if ok("rev-parse", "--verify", "-q", "origin/main") and not ok("rev-parse", "--verify", "-q", "HEAD"):
        git("reset", "-q", "origin/main")  # start from what's on GitHub; our files replace its first README
    git("add", "-A")
    if not ok("diff", "--cached", "--quiet"):
        git("commit", "-q", "-m", message)
    if ok("rev-parse", "--verify", "-q", "origin/main") and not ok("merge-base", "--is-ancestor", "origin/main", "HEAD"):
        # the repo was changed on the website (like README edits): keep those, add ours
        print("  (combining with changes made on the GitHub website - yours from there are kept)")
        git("merge", "-q", "--no-edit", "-X", "theirs", "origin/main")
    git("push", "-q", "-u", "origin", "main")  # stops publishing if it fails
    print(f"  done: https://github.com/{owner_repo}")


def main():
    log = open(os.path.join(ROOT, "publish.log"), "w", encoding="utf-8")
    sys.stdout = Tee(sys.__stdout__, log)
    sys.stderr = Tee(sys.__stderr__, log)
    print(f"publish {datetime.datetime.now():%Y-%m-%d %H:%M}")
    ap = argparse.ArgumentParser()
    ap.add_argument("--game", help="EchoVRCE game folder (ready-at-dawn-echo-arena)")
    ap.add_argument("--version")
    ap.add_argument("--local", action="store_true", help="test build: URLs point at this folder")
    ap.add_argument("--gh", action="store_true", help="create the GitHub release (needs the gh CLI)")
    ap.add_argument("--force", action="store_true", help="rebuild and re-upload every file")
    a = ap.parse_args()

    content_path = os.path.join(ROOT, "addon", "content.json")
    content = json.load(open(content_path, encoding="utf-8"))
    gh = content.get("github", "")
    if not a.local and (gh.startswith("OWNER/") or not REPO_RE.match(gh)):
        if gh and not gh.startswith("OWNER/"):
            print(f'"{gh}" in addon/content.json isn\'t a valid GitHub repo name.')
        ask_repo(content, content_path)
    owner_repo = content.get("github", "")
    if a.gh:  # settle the GitHub account before anything points at it
        owner_repo = gh_check(owner_repo)
    name = content.get("name", "Echo VR Christmas Lobby")
    if not a.local and shutil.which("git") is None:
        sys.exit("Publishing needs Git (the screens live in the repo). Install it with: winget install Git.Git")

    game = a.game or (find_game() or [None])[0]
    if not game:
        sys.exit("Couldn't find an EchoVRCE install with lobby posters. Pass --game <folder>.")
    posters = os.path.join(game, "bin", "win10", "asset_patches", "posters")
    print(f"EchoVRCE posters from: {posters}")

    # where the screens live: in the repo itself (screens/), read by the app from raw.githubusercontent.com
    screens_dir = os.path.join(ROOT, "screens")
    raw = f"https://raw.githubusercontent.com/{owner_repo}/main/screens/"
    if a.local:
        latest_path = os.path.join(ROOT, "latest.local.json")
    else:
        latest_path = os.path.join(screens_dir, "latest.json")
    old_record = os.path.join(ROOT, "latest.json")  # from before the screens moved into the repo
    src_record = latest_path if os.path.exists(latest_path) else (old_record if not a.local and os.path.exists(old_record) else None)
    prev = json.load(open(src_record, encoding="utf-8")) if src_record else None
    prev_files = {f["slot"]: f for f in (prev or {}).get("pc", {}).get("files", [])}
    prev_quest = {f["slot"]: f for f in ((prev or {}).get("quest_data") or {}).get("files", [])}
    prev_overlays = ((prev or {}).get("quest_data") or {}).get("overlays", [])
    prev_decor = ((prev or {}).get("quest_data") or {}).get("decorate", [])
    version = a.version or next_version(prev and prev.get("version"))
    if a.local:
        rel_dir = os.path.join(ROOT, "release", f"v{version}")
    else:
        rel_dir = os.path.join(screens_dir, f"v{version}")
    os.makedirs(rel_dir, exist_ok=True)

    def asset_url(file_name):
        return f"release/v{version}/{file_name}" if a.local else f"{raw}v{version}/{file_name}"

    # files published somewhere else (an older layout or another repo) get published again
    here = "release/" if a.local else raw

    files, quest_files, quest_decor, uploads, changed = [], [], [], [], 0
    for slot, spec in content["slots"].items():
        if spec.get("mode") == "decorate" and slot in QUEST_DECORATE:
            quest_decor.append(dict(QUEST_DECORATE[slot], slot=slot, label=spec.get("label", slot)))
        print(f"  {slot}: {spec.get('label', '')} ({spec.get('mode')})")
        src = os.path.join(posters, slot)
        if not os.path.exists(src):
            print("    not in this EchoVRCE version - skipped")
            continue
        data, check, preview, picture = build_slot(open(src, "rb").read(), spec, os.path.join(ROOT, "addon"), print)
        if data is None:
            continue
        digest = sha256(data)
        label = spec.get("label", slot)
        if picture is not None and slot in QUEST["slots"]:
            print("    Quest version...", end="", flush=True)
            q_entry, q_new = build_quest(slot, picture, label, prev_quest.get(slot), here, a.force, rel_dir, asset_url)
            quest_files.append(q_entry)
            if q_new:
                uploads.append(q_new)
                changed += 1
                print(f" built ({q_entry['gz_size'] / 1e6:.1f} MB download)")
            else:
                print(" unchanged")
        old = prev_files.get(slot)
        if (old and old["sha256"] == digest and old.get("base") == check and not a.force
                and old["url"].startswith(here) and old.get("preview", here).startswith(here)):
            old = dict(old, label=label)
            if not old.get("preview") and preview:  # releases from before previews existed
                pv_name = "preview_" + slot.rsplit(".", 1)[0] + ".jpg"
                open(os.path.join(rel_dir, pv_name), "wb").write(preview)
                uploads.append(pv_name)
                old["preview"] = asset_url(pv_name)
                changed += 1
            files.append(old)
            print("    unchanged")
            continue
        gz = gzip.compress(data, 6, mtime=0)
        gz_name = f"{slot}.gz"
        open(os.path.join(rel_dir, gz_name), "wb").write(gz)
        entry = {"slot": slot, "label": label, "sha256": digest, "size": len(data), "gz_sha256": sha256(gz),
                 "gz_size": len(gz), "url": asset_url(gz_name), "base": check}
        uploads.append(gz_name)
        if preview:
            pv_name = "preview_" + slot.rsplit(".", 1)[0] + ".jpg"
            open(os.path.join(rel_dir, pv_name), "wb").write(preview)
            uploads.append(pv_name)
            entry["preview"] = asset_url(pv_name)
        files.append(entry)
        changed += 1
        print(f"    built ({len(gz) / 1e6:.1f} MB download)")

    removed = [slot for slot in prev_files if slot not in {f["slot"] for f in files}]
    for slot in removed:
        print(f"  {slot}: back to EchoVRCE's own screen")
    changed += len(removed)
    changed += len([s_ for s_ in prev_quest if s_ not in {f["slot"] for f in quest_files}])
    changed += int(prev_decor != quest_decor)
    overlays = []
    if quest_decor:
        print("  Quest slideshows: lights + snow...", end="", flush=True)
        overlays, new_ov = build_overlays(prev_overlays, here, a.force, rel_dir, asset_url)
        uploads += new_ov
        changed += len(new_ov)
        print(" built" if new_ov else " unchanged")

    # lobby decorations (walls, trims, pillars, geos, goals, balls, lighting): published only as patches
    # against each player's own Echo VR files (screens/lobby, made from a finished test set), so none of the
    # game's own art is in the repo. The app checks every patch against the player's file before using it.
    lobby = []
    pack_path = os.path.join(screens_dir, "lobby", "lobby_pack.json")
    if os.path.exists(pack_path):
        pack = json.load(open(pack_path, encoding="utf-8"))
        if pack.get("manifest") != QUEST["manifest"]:
            print("  Quest lobby: made for another Echo VR version - left out")
        else:
            for f in pack["files"]:
                path = os.path.join(screens_dir, "lobby", f["url"])
                if not os.path.exists(path) or os.path.getsize(path) != f["gz_size"]:
                    sys.exit(f"screens/lobby/{f['url']} is missing or damaged - copy the lobby folder again.")
                lobby.append(dict(f, url=("screens/lobby/" if a.local else raw + "lobby/") + f["url"]))
            print(f"  Quest lobby: {len(lobby)} decoration patches ({pack.get('set', '')})")
    # custom tag pictures (screens/tags, our own art): on PC they're extra EchoVRCE asset patches (app 1.6.1+),
    # on Quest a same-size swap of the tag texture (rides along with the lobby files).
    pc_patches = []
    tags_path = os.path.join(screens_dir, "tags", "tags_pack.json")
    if os.path.exists(tags_path):
        tp = json.load(open(tags_path, encoding="utf-8"))
        for t in tp["tags"]:
            for side in ("pc", "quest"):
                f = t[side]
                path = os.path.join(screens_dir, "tags", f["file"])
                if not os.path.exists(path) or os.path.getsize(path) != f["gz_size"]:
                    sys.exit(f"screens/tags/{f['file']} is missing or damaged - copy the tags folder again.")
            url = lambda fn: ("screens/tags/" if a.local else raw + "tags/") + fn
            pc, q = t["pc"], t["quest"]
            pc_patches.append({"slot": "tag_%s.dds" % t["name"], "label": t["label"], "name": t["name"],
                               "type": pc["resource_type"], "buffer": pc["buffer"], "sha256": pc["sha256"],
                               "size": pc["size"], "gz_sha256": pc["gz_sha256"], "gz_size": pc["gz_size"],
                               "url": url(pc["file"]), "base": {"size": pc["base_size"]}})
            lobby.append({"slot": "tag_" + t["name"], "label": t["label"], "name": t["name"], "sha256": q["sha256"],
                          "size": q["size"], "gz_sha256": q["gz_sha256"], "gz_size": q["gz_size"],
                          "url": url(q["file"]), "base": {"size": q["base_size"]}, "result_sha256": q["sha256"]})
        print(f"  Tags: {len(tp['tags'])} custom tag picture(s)")
    prev_tags = sorted((f["slot"], f["sha256"]) for f in (prev or {}).get("pc_patches", []))
    changed += int(prev_tags != sorted((f["slot"], f["sha256"]) for f in pc_patches))
    prev_lobby = {f["slot"]: f.get("result_sha256") for f in ((prev or {}).get("quest_data") or {}).get("lobby", [])}
    changed += int(prev_lobby != {f["slot"]: f["result_sha256"] for f in lobby})

    latest = {
        "schema": SCHEMA,
        "name": name,
        "version": version,
        "published": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "repo": owner_repo,
        "pc": {"target": "bin/win10/asset_patches", "folder": "posters_xmas", "files": files},
        "quest_data": {"manifest": QUEST["manifest"], "type": QUEST["type"], "meta_type": QUEST["meta_type"],
                       "files": quest_files, "lobby": lobby,
                       "decorate": quest_decor, "overlays": overlays} if (quest_files or quest_decor or lobby) else None,
        "pc_patches": pc_patches,
        "installer": (prev or {}).get("installer"),
    }

    # the app: the only thing in the main repo's release (".../releases/latest/download/EchoChristmasLobby.exe")
    exe = os.path.join(ROOT, "dist", "EchoChristmasLobby.exe")
    ver_file = os.path.join(ROOT, "dist", "installer-version.txt")
    installer_changed, app_tag = False, ""
    exe_out = os.path.join(rel_dir if a.local else os.path.join(ROOT, "release"), "EchoChristmasLobby.exe")
    os.makedirs(os.path.dirname(exe_out), exist_ok=True)
    if os.path.exists(exe) and os.path.exists(ver_file):
        app_version = open(ver_file).read().strip()
        app_tag = f"v{app_version}"
        if a.local:
            update_url = os.path.abspath(latest_path)
            exe_url = f"release/v{version}/EchoChristmasLobby.exe"
        else:
            update_url = f"{raw}latest.json"
            exe_url = f"https://github.com/{owner_repo}/releases/download/{app_tag}/EchoChristmasLobby.exe"
        stamped = stamp_installer(open(exe, "rb").read(), update_url)
        open(exe_out, "wb").write(stamped)
        inst = {"version": app_version, "sha256": sha256(stamped), "url": exe_url}
        installer_changed = not latest["installer"] or latest["installer"]["sha256"] != inst["sha256"]
        latest["installer"] = inst
    else:
        print("  (no dist/EchoChristmasLobby.exe - releasing without the app)")

    if not changed and not installer_changed and not a.force and prev and src_record == latest_path:
        print("\nThe screens haven't changed since version " + prev["version"] + " - no new release needed.")
        shutil.rmtree(rel_dir, ignore_errors=True)
        if a.gh and not a.local:
            push_source(owner_repo, "Update the add-on page")
            if app_tag and not release_exists(owner_repo, app_tag):
                publish_app(owner_repo, app_tag, exe_out, name)
            tidy_old_releases(owner_repo, app_tag)
            print(f"\nLink for friends: https://github.com/{owner_repo}/releases/latest/download/EchoChristmasLobby.exe")
        return

    if a.local:
        built = os.path.join(rel_dir, "latest.json")
        with open(built, "w", encoding="utf-8", newline="\n") as fh:
            json.dump(latest, fh, indent=2)
        shutil.copy2(built, latest_path)  # relative URLs resolve from the project folder
        print(f"\nVersion {version}: {changed} new screen file(s) -> {rel_dir}")
        if os.path.exists(exe_out):
            shutil.copy2(exe_out, os.path.join(ROOT, "EchoChristmasLobby-TEST.exe"))
            print("Test app: EchoChristmasLobby-TEST.exe (installs this local build on this PC only)")
        return

    # screens + latest.json go into the repo (screens/), old versions nobody points at any more are tidied away
    with open(latest_path, "w", encoding="utf-8", newline="\n") as fh:
        json.dump(latest, fh, indent=2)
    used = {u.split("/screens/", 1)[1].split("/")[0]
            for f in files + quest_files + overlays for u in (f["url"], f.get("preview", "")) if "/screens/" in u}
    for d in os.listdir(screens_dir):
        if d.startswith("v") and d not in used and os.path.isdir(os.path.join(screens_dir, d)):
            shutil.rmtree(os.path.join(screens_dir, d), ignore_errors=True)
    if os.path.exists(old_record):
        os.remove(old_record)
    print(f"\nVersion {version}: {changed} new screen file(s) -> {rel_dir}")
    if not a.gh:
        print("Push this folder to GitHub (git add -A, commit, push) to publish it.")
        return
    push_source(owner_repo, f"Publish screens {version}")
    if app_tag and (installer_changed or not release_exists(owner_repo, app_tag)):
        publish_app(owner_repo, app_tag, exe_out, name)
    tidy_old_releases(owner_repo, app_tag)
    old = (prev or {}).get("files_repo")
    if old and subprocess.run(["gh", "repo", "view", old], capture_output=True).returncode != 0:
        old = None  # already deleted
    if old:  # copies installed before the move still read the old files repo
        print(f"\nTelling copies installed earlier (they still look in {old}) about the new version...")
        run(["gh", "release", "create", f"v{version}", latest_path, "--repo", old, "--latest",
             "--title", f"Moved {version}", "--notes", f"The screens moved to {owner_repo}."], check=False)
        print(f"  Once you've run the new EchoChristmasLobby.exe on your PC (and given friends' copies a day to update\n"
              f"  themselves), you can delete {old}: on GitHub, open it, Settings, then Delete this repository.")
    print(f"\nPublished {version}. Everyone's add-on picks it up within the hour.")
    print(f"Link for friends: https://github.com/{owner_repo}/releases/latest/download/EchoChristmasLobby.exe")


if __name__ == "__main__":
    main()
