# huawei-health-mcp

Log meals in Huawei Health by sending Claude a photo.

Huawei Health's meal log has no API I could use, so this MCP server drives the real app on a spare Android phone over adb. The AI works out the food and the calories; the server finds the closest entry in Huawei's food list, saves it, and checks the result on screen. The meal then syncs to every phone on the same Huawei account.

Project page: [android.thozoz.vip](https://android.thozoz.vip)

## How it works

```
Claude ── HTTPS + key ──> Cloudflare Tunnel ──> MCP server (Go) ── adb over Wi-Fi ──> Android phone
```

The server reads the screen through Android's UI Automation and finds buttons by their text rather than by fixed coordinates. If a screen is not what it expects, it stops and returns the error with a screenshot. If Huawei Health hangs or gets stuck before anything is entered, the server closes it and opens it again.

## Tools

| Tool | What it does |
|---|---|
| `search_food` | Search Huawei's food list, with kcal per 100 g or ml |
| `log_meal` | Add a food to a meal and verify it on screen |
| `list_meals` | Read a day's meals and total |
| `move_meal` | Copy a meal to another day, then delete the original after approval |
| `delete_meal` | Delete a meal, only if it still matches the list you approved |
| `get_daily_summary` | Steps, distance, burned and eaten kcal, goals, macros of one of the last 31 days |
| `list_workouts` | Workouts between two days |
| `get_workout` | Heart rate, zones, pace, cadence, elevation and splits of one workout |
| `restart_phone` | Restart the phone, after you say yes |
| `update` | Install the newest GitHub release on the server |
| `screenshot`, `ui_dump`, `tap`, `swipe`, `type_text`, `key`, `open_app`, `device_status` | General phone control |

There is no shell tool on purpose: the server is reachable from the internet.

## Things the app taught me

- Huawei keeps one entry per food and meal. Saving the same food again silently overwrites the first amount, so `log_meal` refuses unless you ask for it.
- Watch data comes to the server's phone through Huawei's cloud, after the app on your own phone has uploaded it. The health tools return the time of the last sync, and `null` where the app has no value.
- While a page loads it can show the total of one moment and the list of another. A day only counts as read when the total matches its foods and two reads in a row agree.
- `adb shell input text` cannot type `ş`, `ğ` or `ı`. Text goes through the clipboard instead.
- The `uiautomator dump` command starts a new Java VM each time and took seconds per read. A small helper (`helper/`) stays open on the phone and answers in about 0.2 seconds. If it fails, the server goes back to the command.

## Setup

You need Go 1.26+, `adb`, and an Android phone with USB debugging and Huawei Health signed in. The phone's language must be English.

```sh
go build -o kalorihuawei .
openssl rand -hex 32 > ~/.kalorihuawei-token    # the key clients must send
echo 1234 > ~/.kalorihuawei-pin                 # the phone's PIN, if it has one
./kalorihuawei -serial <adb serial or ip:5555>
```

The MCP endpoint is `http://127.0.0.1:8080/mcp`, with the header `Authorization: Bearer <key>`. In Claude, add it as a custom connector with that header.

To run it as a service on Debian:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/kalorihuawei .
scp dist/kalorihuawei deploy/* root@<server>:kh/
ssh root@<server> 'cd kh && sh install.sh <phone-ip>:5555'
```

Then put the PIN in `/etc/kalorihuawei/pin`, authorize the printed adb key on the phone, and run `systemctl start kalorihuawei`. The service listens on port 8080 on all interfaces over plain HTTP, so put HTTPS in front of it.

For an alert when the phone is unreachable for about 3 minutes, set `NTFY_URL` (an [ntfy](https://ntfy.sh) topic URL) and, if the topic needs it, `NTFY_TOKEN` in `/etc/kalorihuawei/env`.

Set `SITE_DIR` in `/etc/kalorihuawei/env` to also serve a folder as a public page at `/`.

### Updates

Pushing a tag like `v0.2.0` builds a release on GitHub. Tell Claude to update the MCP server and it calls `update`: a root service downloads the newest release, checks its SHA-256, restarts the server, and goes back to the old binary if the new one does not answer. It replaces only the binary; after changes in `deploy/`, run `install.sh` again. In the first minute after a release GitHub can still serve the old one; `update` then changes nothing, so call it again.

### Phone scripts (optional, need root and Magisk)

| File | Purpose |
|---|---|
| `phone/service.d/wifi-adb.sh` | adb over Wi-Fi after every boot, open only to the IPs you list |
| `phone/service.d/adb-recovery.sh` | Turns USB debugging back on at boot for trusted PCs |
| `phone/service.d/charge-limit.sh` | Makes the LineageOS charge limit work on the Galaxy A21s |
| `phone/service.d/touchblock.sh`, `phone/touchblock/` | Disables a broken touchscreen that taps by itself |

## Limits

- Usually 2 to 15 seconds per call, because it uses the app like a person would. When Huawei Health is closed, hangs, or the phone has just booted, a call can take 30 to 90 seconds.
- Only foods in Huawei's list, in g or ml. For anything else, pick the closest food and adjust the amount to match the calories.
- An update to Huawei Health can break the flows.

Personal project, not affiliated with Huawei. For general phone control, see [droidmcp](https://github.com/thozoz/droidmcp).

## Tests

```sh
go test ./...
```

Rebuild the phone helper after changing `helper/Helper.java`:

```sh
javac --release 11 -cp $ANDROID_HOME/platforms/android-36/android.jar -d out helper/Helper.java
d8 --release --min-api 34 --output out out/Helper.class && cp out/classes.dex helper/helper.dex
```
