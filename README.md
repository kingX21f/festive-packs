# Echo VR Christmas Lobby

Christmas screens for the Echo VR lobby on **EchoVRCE**: the big center screen, the lounge posters and both
info slideshows. One app installs them, keeps them up to date and takes them back out.

![The app](docs/app-installed.png)

---

## PC: step by step

**You need:** Echo VR running through EchoVRCE on Windows 10 or 11. Start Echo VR once before installing.

1. **Download** [EchoChristmasLobby.exe](https://github.com/kingX21f/festive-packs/releases/latest).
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

> **How it works on Quest:** EchoVRCE on Quest has no screen-patch folder like the PC version, so the app
> puts the screens into Echo VR's own data on the headset, the way texture-editor tools do. It adds one
> data file and points Echo VR's file list at it. Only pictures change, nothing about gameplay, and
> **Remove from Quest** puts the original file list back. The Quest gets the same screens as the PC: the big
> center screen, the two lounge posters, and both slideshows with EchoVRCE's newer slides (the Echo Master
> League, the guilds, the Echo VR Lounge Discord) with string lights and snow. The app converts the PC
> slideshows to the Quest's format while it installs, which takes a minute or two.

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

1. On the Quest page, click **Install on Quest**. If Echo VR is open on the headset, it closes.
   It takes a minute or two, and about 100 MB is copied to the headset.
2. Start Echo VR on the headset and go to the lobby.
3. With the Quest still plugged in, the Quest page says whether Echo VR loaded the screens the last time it started.

After that, the app keeps the Quest up to date whenever it's plugged in and Echo VR isn't running on it.
If an Echo VR update replaces the game's data, the Christmas screens go away with it. Click **Install on Quest** again.

**To remove it from a Quest,** plug the Quest in and click **Remove from Quest** on the Quest page,
or **Settings → Remove**. You can also run `quest\quest-remove.bat`, described below.
The app keeps a copy of the headset's original file list on this PC for this, in
`%LOCALAPPDATA%\EchoChristmasLobby\backups\quest`. If that copy is ever lost, reinstalling Echo VR on the headset
also brings its own screens back.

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
| `quest\quest-check.bat` | Shows whether the Quest is connected and allowed, and whether Echo VR's data is there. Changes nothing. |
| `quest\quest-report.bat` | Makes a Quest report zip on your Desktop: headset model, Echo VR version and which data files are there. |
| `quest\quest-remove.bat` | Takes the Christmas screens off the Quest, using the backup the app made. |
| `quest\quest-pull-data.bat` | Copies Echo VR's Quest data to this PC (about 1.6 GB), for working on the add-on. |

These are the `adb` commands the app and scripts use to look around, if you'd rather type them yourself:

```bat
:: is the headset connected and allowed? ("device" = yes, "unauthorized" = put it on and press Allow)
adb devices

:: is Echo VR there?
adb shell pm list packages com.readyatdawn.r15

:: Echo VR's data on the headset: the file lists (manifests) and the data (packages)
adb shell ls -la /sdcard/Android/media/com.readyatdawn.r15/files/_data/*/rad15/android/manifests
adb shell ls -la /sdcard/Android/media/com.readyatdawn.r15/files/_data/*/rad15/android/packages
```

**How the install works:**
1. Echo VR keeps its files in big data packages, plus a file list (`manifests/48037dc70b0ecab2`) that says where each file is.
2. The app writes the Christmas screens into one new package, `packages/48037dc70b0ecab2_2`, as ASTC textures,
   the format the Quest uses. They're in a finer format than Echo VR's own (4x4 ASTC for the center screen and
   posters, 6x6 for the slideshows, instead of 8x8), so they stay sharp from a distance, and the app updates
   each screen's texture info to match. The two slideshows are the PC's slides, converted. A slot that's empty
   on PC keeps the Quest's own slide, with lights and snow laid over it.
3. In the file list, only the entries for those five textures point at the new package. Echo VR's own packages
   aren't changed.
4. A copy of the original file list stays on your PC. Removing puts it back and deletes the new package.

EchoVRCE's start-up check on the headset records a checksum of the file list, so it sees a different one while
the screens are in.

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
| Quest screens went away after an Echo VR update | The update replaced the game's data. Click **Install on Quest** again. |
| Echo VR on the Quest acts up after installing | Click **Remove from Quest**. That puts Echo VR's own files back. |
| Something else | In the app, click **Settings → Open log**, and send the log to the add-on maker. |

---

Gato :)
