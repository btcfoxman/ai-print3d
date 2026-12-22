"""Check launch readiness or update only the Print3D sales settings over SSH."""
import argparse
import json
from pathlib import Path
import re
import shlex
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
ALIPAY = ["ALIPAY_BASE_URL", "ALIPAY_APP_ID", "ALIPAY_SECRET", "ALIPAY_CHECKOUT_URL"]
LEGACY = ("TOKENHUB_KEY SUPPORT_EMAIL STRIPE_SECRET STRIPE_WEBHOOK WX_APPID "
          "WX_SECRET WX_MCHID WX_SERIAL WX_KEY_PATH WX_PUBLIC_PATH WX_PUBLIC_ID WX_V3").split()
SSH = ["ssh", "-T", "-i", str(Path.home() / ".ssh/id_ed25519"),
       "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
       "-o", "ConnectTimeout=10", "print3ddeploy@159.75.55.70"]

# The remote process accepts values only over stdin. Never put them in a command line.
REMOTE = r"""
import fcntl, json, os, sys, tempfile, uuid, urllib.request
from pathlib import Path
os.chdir('/data/docker/ai-print3d')
os.umask(0o077)
lock=open('runtime/deploy.lock','a')
fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
p=Path('.env')
old=p.read_text()
pairs=dict(line.split('=',1) for line in old.splitlines() if '=' in line)
rev=Path('releases/current').read_text().strip()
payload=json.load(sys.stdin)
if not payload:
    req=urllib.request.Request('http://127.0.0.1:18301/api/v1/admin/launch',
        headers={'Authorization':'Bearer '+pairs['ADMIN_TOKEN']})
    with urllib.request.urlopen(req,timeout=5) as r:
        data=json.load(r)
    print(json.dumps(dict(revision=rev, **{k:data[k] for k in ['sales','remaining','alipay','us','cn','missing']})))
    sys.exit(0)
lines=[s for s in old.splitlines() if s.split('=',1)[0].strip() not in payload]
for k,v in payload.items():
    lines.append(k+'='+v)
backup=Path('backups')/('launch-'+uuid.uuid4().hex+'.env')
with backup.open('x') as f:
    f.write(old)
with tempfile.NamedTemporaryFile(mode='w',dir='.',delete=False) as f:
    f.write('\n'.join(lines)+'\n')
    f.flush()
    os.fsync(f.fileno())
os.replace(f.name,p)
print(json.dumps(dict(revision=rev,backup=str(backup))))
"""


def settings(file, channels):
    values = {}
    for line in file.read_text(encoding="utf-8-sig").splitlines():
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        k, sep, v = line.partition("=")
        if not sep or k not in LEGACY + ALIPAY + ["IAPI_KEY","AIID_KEY"] or k in values:
            sys.exit("Unexpected or repeated entry in launch file")
        values[k] = v.strip()
    required = ["SUPPORT_EMAIL", "AIID_KEY"]
    if values.get("TOKENHUB_KEY"):
        required.append("TOKENHUB_KEY")
    if values.get("IAPI_KEY"):
        required.append("IAPI_KEY")
    if "alipay" in channels:
        required += ALIPAY[:3]
    if "us" in channels:
        required += LEGACY[2:4]
    if "cn" in channels:
        required += LEGACY[4:]
    missing = [k for k in required if not values.get(k)]
    if missing:
        sys.exit("Missing: " + ", ".join(missing))
    values = {k: values[k] for k in required} | (
        {"ALIPAY_CHECKOUT_URL": values.get("ALIPAY_CHECKOUT_URL", "")} if "alipay" in channels else {}
    )
    for k in ("ALIPAY_BASE_URL", "ALIPAY_CHECKOUT_URL"):
        if values.get(k) and not values[k].startswith("https://"):
            sys.exit("HTTPS required for " + k)
    for k in ("WX_KEY", "WX_PUBLIC") if "cn" in channels else ():
        path = Path(values.pop(k + "_PATH"))
        pem = path.read_text(encoding="ascii").strip()
        label = "PRIVATE KEY" if k == "WX_KEY" else "PUBLIC KEY"
        if not re.fullmatch(r"-----BEGIN " + label + r"-----\n[A-Za-z0-9+/=\n]+\n-----END " + label + "-----", pem):
            sys.exit("Invalid PEM for " + k)
        values[k] = pem.replace("\n", r"\n")
    for k, v in values.items():
        if not v.isascii() or not v.isprintable() or any(c in v for c in "'\"$#"):
            sys.exit("Unsupported dotenv characters in " + k)
    if "us" in channels and (not values["STRIPE_SECRET"].startswith(("sk_live_", "rk_live_")) or not values["STRIPE_WEBHOOK"].startswith("whsec_")):
        sys.exit("Production Stripe key and endpoint signing secret required")
    if "cn" in channels and (len(values["WX_V3"]) != 32 or not values["WX_APPID"].startswith("wx")):
        sys.exit("Check WX_V3 and WX_APPID")
    if not re.fullmatch(r"[^@\s]+@[^@\s]+\.[^@\s]+", values["SUPPORT_EMAIL"]):
        sys.exit("Check SUPPORT_EMAIL")
    return values


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("action", choices=["check", "status", "stage", "open", "pause"])
    cli.add_argument("--file", type=Path, default=ROOT / ".local/launch.env")
    cli.add_argument("--channels", nargs="+", choices=["alipay","cn","us"], default=["alipay"],
                     help="Enabled channels. cn means WeChat mini program.")
    args = cli.parse_args()
    updates = {}
    if args.action in ("check", "open", "stage"):
        updates = settings(args.file, args.channels)
        updates["PAYMENT_CHANNELS"] = ",".join(args.channels)
        if args.action == "check":
            print("Local fields present. Provider permissions have not been verified.")
            return
    if args.action != "status":
        updates["SALES_ENABLED"] = "true" if args.action == "open" else "false"
    response = subprocess.run(
        SSH + ["python3 -c " + shlex.quote(REMOTE)], input=json.dumps(updates),
        capture_output=True, text=True, timeout=30,
    )
    if response.returncode:
        sys.exit("Remote operation failed. Check SSH, deployed revision and deployment lock.")
    result = json.loads(response.stdout)
    rev = result["revision"]
    if not re.fullmatch("[0-9a-f]{40}", rev):
        sys.exit("Unexpected release SHA")
    print(json.dumps(result, indent=2))
    if updates:
        print("Applying configuration through GitHub Actions. Run status after deployment.", flush=True)
        subprocess.run(["gh", "workflow", "run", "production-docker.yml",
                        "--repo", "btcfoxman/ai-print3d", "--ref", "main",
                        "-f", "deploy_existing_sha=" + rev], check=True)


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.SubprocessError):
        sys.exit("Check input files, SSH and GitHub Actions. Confirm live settings with status.")
