# huawei-health-mcp

Log meals in Huawei Health by sending Claude a photo.

Huawei Health's meal log has no API I could use, so this MCP server drives the real app on a spare Android phone over adb. The AI works out the food and the calories; the server finds the closest entry in Huawei's food list, saves it, and checks the result on screen. The meal then syncs to every phone on the same Huawei account.

Project page: [android.thozoz.vip](https://android.thozoz.vip)

<img src="site/huawei-arama.png" width="320" alt="Food search in Huawei Health">

## How it works

```
Claude ── HTTPS + key ──> Cloudflare Tunnel ──> MCP server (Go) ── adb over Wi-Fi ──> Android phone
```

The server reads the screen with `uiautomator` and finds buttons by their text rather than by fixed coordinates. If a screen is not what it expects, it stops and returns the error with a screenshot.

## Tools

| Tool | What it does |
|---|---|
| `search_food` | Search Huawei's food list, with kcal per 100 g or ml |
| `log_meal` | Add a food to a meal and verify it on screen |
| `list_meals` | Read a day's meals and total |
| `move_meal` | Copy a meal to another day, then delete the original after approval |
| `delete_meal` | Delete a meal, only if it still matches the list you approved |
| `screenshot`, `ui_dump`, `tap`, `swipe`, `type_text`, `key`, `open_app`, `device_status` | General phone control |

There is no shell tool on purpose: the server is reachable from the internet.

## Things the app taught me

- Huawei keeps one entry per food and meal. Saving the same food again silently overwrites the first amount, so `log_meal` refuses unless you ask for it.
- While a page loads it can show the total of one moment and the list of another. A day only counts as read when the total matches its foods and two reads in a row agree.
- `adb shell input text` cannot type `ş`, `ğ` or `ı`. Text goes through the clipboard with a small helper (`clip/`).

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

### Phone scripts (optional, need root and Magisk)

| File | Purpose |
|---|---|
| `phone/service.d/wifi-adb.sh` | adb over Wi-Fi after every boot, open only to the IPs you list |
| `phone/service.d/adb-recovery.sh` | Turns USB debugging back on at boot for trusted PCs |
| `phone/service.d/touchblock.sh`, `phone/touchblock/` | Disables a broken touchscreen that taps by itself |

## Limits

- Slow: 10 to 60 seconds per call, because it uses the app like a person would.
- Only foods in Huawei's list, in g or ml. For anything else, pick the closest food and adjust the amount to match the calories.
- An update to Huawei Health can break the flows.

Personal project, not affiliated with Huawei. For general phone control, see [droidmcp](https://github.com/thozoz/droidmcp).

## Tests

```sh
go test ./...
```

Rebuild the clipboard helper after changing `clip/Clip.java`:

```sh
javac --release 11 -cp $ANDROID_HOME/platforms/android-36/android.jar -d out clip/Clip.java
d8 --release --min-api 34 --output out out/Clip.class && cp out/classes.dex clip/clip.dex
```
