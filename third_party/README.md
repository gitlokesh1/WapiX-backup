# third_party — vendored whatsmeow fork

## Kya hai

`whatsmeow/` me hamara apna **whatsmeow fork** vendored hai (module
`go.mau.fi/whatsmeow`, `go.mod` me `replace` se joda gaya hai). Ye upstream
ka seedha copy NAHI hai — isme hamare session-suraksha patch lage hain.

## Vendor kyun kiya

- Fork ke patch har build ke saath pakke taur par chalein — koi `go get -u`
  ya module-cache ki gadbad unhe chup-chaap hata na sake.
- Upstream update **patch-surakshit tareeke** se hoga: nayi upstream file
  ek-ek karke diff karke laayi jayegi aur local patch uspar dobara lagaye
  jayenge — poori directory kabhi andha-overwrite nahi hogi.
  (Sabak: 2026-10-20 ko wholesale overwrite se DeviceProps patch kho gaya
  tha; wahi galti dobara nahi hogi.)
- Self-host license wale customer ko wahi code milega jo hamare server par
  chalta hai — bahari module version par nirbharta nahi.

## Fork ka aadhar

- **Upstream aadhar:** whatsmeow `c9d56b9` (Dec 2026 ka upstream apply,
  47 upstream badlav ke saath).
- **Teen session-suraksha patch:**
  1. **515→401 guard** (`lastStream515At`, `client.go` +
     `connectionevents.go`): reconnect (515) ke 30 second ke andar aane
     wala 401 purani slot ki safai hai, asal logout nahi — session
     NAHI mitta.
  2. **403 par session-delete rokna** (`types/events/events.go`,
     `IsLoggedOut()`): 403 (lock/checkpoint) asthayi sthiti ho sakti hai;
     upstream use logged-out maan kar store mita deta tha, fork session
     bachakar rakhta hai.
  3. **SkipBrokenAppStatePatches** (`appstate.go`, opt-in client flag):
     app-state sync me kharab patch aaye to poora session kaatne ke bajaye
     patch chhod diya jaata hai. Engine har client par ye flag ON rakhta
     hai.
- **Saath me:** `SynchronousAck` + `EnableDecryptedEventBuffer` client
  flag engine ON rakhta hai (disconnect ke samay message khoने ka khatra
  ghata hai), aur fork ke DeviceProps patch (Linked Devices me
  "Google Chrome (Windows)" pehchan) bhi isi copy me hai.

## Niyam

- Is directory ki file **haath se mat badlo** — badlav pehle fork ke asal
  repo me hoga, phir yahan copy aayegi, taaki dono jagah ek hi sach rahe.
- Upstream apply ke samay har file diff karo aur upar wale patch dobara
  lagao; apply ke baad `lastStream515At`, 403 wala `IsLoggedOut`, aur
  `SkipBrokenAppStatePatches` ki maujoodgi grep se pusht karo.
