# Echo VR Christmas Lobby

Christmas screens for the Echo VR lobby on **EchoVRCE**: the big center screen, the lounge posters and both
info slideshows. One app installs them, keeps them up to date and takes them back out.

![The app](docs/app-installed.png)

### ⬇ [Download EchoChristmasLobby.exe](https://github.com/kingX21f/festive-packs/releases/latest/download/EchoChristmasLobby.exe)

---

## Is it safe? Can I get banned?

It only swaps **pictures in the lobby, on your own screen**. It uses EchoVRCE's own poster-swap system
(`bin\win10\asset_patches`), the same system EchoVRCE uses to show its lobby posters.

- `echovr.exe`, the game's data files and EchoVRCE's own posters are never changed.
- Nothing about gameplay changes, and nobody else sees anything different.
- If EchoVRCE changes one of its screens, the app leaves that screen alone until the add-on is updated.
  It never forces a file that doesn't match.

---

## PC: step by step

**You need:** Echo VR running through EchoVRCE on Windows 10 or 11. Start Echo VR once before installing.

1. **Download** [EchoChristmasLobby.exe](https://github.com/kingX21f/festive-packs/releases/latest/download/EchoChristmasLobby.exe).
2. **Close Echo VR** if it's running.
3. **Run the exe.**
   If Windows says *"Windows protected your PC"*, click **More info**, then **Run anyway**.
   The app isn't code-signed, so Windows doesn't recognize it yet.
4. The app finds Echo VR by itself.
   - If it says *Echo VR wasn't found*, click **CHOOSE FOLDER** and pick your `ready-at-dawn-echo-arena` folder.
   - If the EchoVRCE launcher manages your copy, it's inside `ready-at-dawn-echo-arena\bin\win10\pc-latest\`.
5. Click **INSTALL**. The lights across the top fill up while it downloads (about 25 MB).
   If your game is under `Program Files`, Windows may ask for permission. Click **Yes**.
6. When it says **Christmas screens are on**, start Echo VR and go to the lobby. 🎄

**Updates** happen on their own. The app checks every hour, and when you sign in to Windows, while Echo VR is closed.
You can turn that off in **Settings**.

**To remove it,** use either:
- the app: **Settings → Remove**, or
- Windows: **Settings → Apps → Echo VR Christmas Lobby → Uninstall**.

EchoVRCE's own screens come back exactly as they were.

| | |
|---|---|
| ![Installing](docs/app-installing.png) | ![Screens](docs/app-screens.png) |

---

## Quest: step by step

> **Status:** Quest screens are still being made. Quest uses a different picture format than PC.
> Until they're out, the app can connect to your Quest and make a **Quest report**. The report tells us
> exactly what format your headset needs. Send it to the add-on maker to help get Quest screens out.
> When they're published, the same steps below install them.

**You need:**
- EchoVRCE installed on the Quest, and Echo VR started on the headset at least once.
- A **USB-C data cable**. Some cables only charge; those won't work.
- **Developer mode** turned on.

### 1. Turn on developer mode (one time)

1. Make a free Meta developer account at <https://developers.meta.com/horizon/>.
   - Create or join a "team" (any name).
   - **Verify** the account with a phone number or a payment method. You must be 18 or older.
2. On your phone, open the **Meta Horizon** app and sign in with that account.
3. Tap your headset, then go to **Headset settings → Developer mode**, and turn it **on**.
4. Restart the headset.

### 2. Connect the Quest to the app

1. Plug the Quest into your PC with the USB-C data cable.
2. Open **EchoChristmasLobby.exe** and go to the **Quest** page.
3. If the app asks, click **Get USB tools**. It downloads Android's `adb` from Google, about 7 MB.
   If you already have SideQuest or Android Studio, it uses their copy instead.
4. **Put the headset on.** Select **Allow** on the *"Allow USB debugging?"* message.
   Tick **Always allow from this computer** so it doesn't ask again.
5. The three steps on the Quest page turn green, and the headset picture says **Quest connected**.

![Quest page](docs/app-quest.png)

### 3. Install

- **When Quest screens are out:** click **Install on Quest**, then restart Echo VR on the headset.
  After that, the app keeps your Quest updated whenever it's plugged in.
- **Until then:** click **Make Quest report**. A zip file is saved to your Desktop. Send it to the add-on maker.
  The report holds no personal data: only the headset model, the EchoVRCE version and the screen file formats.

**To remove it from a Quest,** plug the Quest in, then click **Settings → Remove** in the app.
Or use `quest\quest-remove.bat`, described below.

---

## Quest with adb yourself (advanced)

The `quest\` folder in this repo has small scripts that do the Quest steps with plain `adb`, no app needed.
They look for `adb` in these places, in order:
1. Your PATH
2. SideQuest
3. Android Studio
4. The copy the app downloads

| Script | What it does |
|---|---|
| `quest\quest-check.bat` | Shows whether the Quest is connected and allowed. Also shows whether EchoVRCE and its patch folder are there. |
| `quest\quest-report.bat` | Makes the same Quest report zip as the app, on your Desktop. |
| `quest\quest-remove.bat` | Takes the Christmas screens off the Quest and gives EchoVRCE its own screens back. |

These are the `adb` commands the app and scripts use, if you'd rather type them yourself:

```bat
:: is the headset connected and allowed? ("device" = yes, "unauthorized" = put it on and press Allow)
adb devices

:: is EchoVRCE there?
adb shell pm list packages com.readyatdawn.r15

:: EchoVRCE's patch list and its lobby posters
adb shell ls -la /sdcard/Android/media/com.readyatdawn.r15/asset_patches
adb shell ls -la /sdcard/Android/media/com.readyatdawn.r15/asset_patches/posters

:: back up the patch list before changing anything
adb pull /sdcard/Android/media/com.readyatdawn.r15/asset_patches/manifest.json manifest-backup.json
```

**How the install works:**
1. The Christmas pictures go into `asset_patches/posters_xmas/` on the headset.
2. In `asset_patches/manifest.json`, the entries for those screens change from `posters/<file>` to `posters_xmas/<file>`.
3. Removing the add-on changes them back and deletes `posters_xmas`.

That's all of it. Nothing else on the headset is touched.

---

## Troubleshooting

| What you see | What to do |
|---|---|
| *Windows protected your PC* | Click **More info → Run anyway**. The app isn't code-signed. |
| *Echo VR wasn't found* | Click **CHOOSE FOLDER** and pick the `ready-at-dawn-echo-arena` folder that has `bin\win10\asset_patches` inside. |
| *Close Echo VR to install* | Close the game fully, then click Install again. |
| *Couldn't reach the download page* | Check your internet connection, then click **TRY AGAIN**. |
| A screen still looks like EchoVRCE's | EchoVRCE changed that screen. It updates when the add-on does. |
| Quest shows *Waiting for you to allow* | Put the headset on and press **Allow** for USB debugging. |
| Quest never shows up | Use a data cable, not a charge-only one, and check that developer mode is on. You can also try another USB port. |
| Something else | In the app, click **Settings → Open log**, and send the log to the add-on maker. |

---

## For developers: how it's made

Everything that builds the add-on is in this repo:

| Path | What |
|---|---|
| `addon/content.json`, `addon/art/` | What each lobby screen shows: the pictures and the mode (image, framed, decorate or keep) |
| `tools/publish.py`, `publish.bat` | Builds the Christmas screens from EchoVRCE's posters and publishes a release |
| `tools/evrtheme/` | DDS texture reading and writing (BC1, BC3, BC7…), and the snow and lights decorations |
| `installer/` | The Windows app and updater. It's written in Go with only the standard library, and draws its own window (`app_ui.go`, `gfx.go`, `text.go`, `win_windows.go`) |
| `installer/assets/` | The app's fonts (Anton and Inter, both under the SIL Open Font License), icon and built-in picture. Remake them with `tools/make_fonts.py` and `tools/make_icon.py` |
| `quest/` | The adb scripts above |

**How publishing works:**
- `publish.bat` builds the screens and uploads them, with `latest.json` (what installed copies read), to the
  [`festive-packs-files`](https://github.com/kingX21f/festive-packs-files) repo.
- The release page here only ever has **EchoChristmasLobby.exe**.
- Installed copies check `latest.json` every hour.
- Downloads are checked with SHA-256 before anything is used.
- `TEST_LOCALLY.bat` builds everything without publishing and makes a test app for your own PC.

**To change the app:**
1. Edit the files in `installer/`.
2. Raise `appVersion` in `installer/main.go`.
3. Run `installer\build.bat`. It needs Go from <https://go.dev/dl/>.
4. Run `publish.bat`. Installed copies update themselves.
