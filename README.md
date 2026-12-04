# HSP-Google-Calendar

Google-Kalender-Plugin für HomeSphere. Es zeigt die Kalender eines oder mehrerer Google-Konten im Kalender von HomeSphere an und lässt
dort **Termine eintragen, ändern und löschen**. Plugin-ID: `googlecalendar`, Name „Google Kalender“ / „Google Calendar“. Es nutzt die
Google Calendar API v3 und meldet sich per OAuth an („Mit Google anmelden“); Passwörter von Google sieht das Plugin nie.

> **Hinweis ohne dieses Plugin:** Wer nur Termine lesen will, braucht das Plugin nicht zwingend. In Google Kalender gibt es unter
> *Einstellungen → Kalender integrieren → „Geheime Adresse im iCal-Format“* eine private ICS-Adresse; sie lässt sich in HomeSphere
> direkt als ICS-Kalender eintragen. Das Plugin lohnt sich, wenn man ohne geheime Adressen arbeiten will, mehrere Konten und alle
> Kalender eines Kontos auf einmal möchte (auch geteilte), Termine eintragen will, Farben übernehmen und eine Verbindungsanzeige je Konto braucht.

## Neu in 0.2.0

- **Termine eintragen:** Neue Termine, Änderungen (Titel, Beginn/Ende, ganztägig, Ort, Beschreibung) und Löschen aus dem Kalender von HomeSphere
  heraus, in allen Kalendern, in denen das Google-Konto **Schreiber oder Inhaber** ist (die Stufe „Bearbeiten“ in HomeSphere ist zusätzlich nötig).
- **Richtige OAuth-Anmeldung:** Statt eine Adresse abzutippen genügt ein Klick auf „Mit Google anmelden“. Google schickt den Browser an die
  OAuth-Adresse von HomeSphere zurück, der Rest passiert von selbst. Der alte Weg (Adresse einfügen) bleibt unter „Weitere Optionen“ für
  Installationen ohne https-Adresse.
- **Konten der Version 0.1.x** bleiben nur lesend, bis man in der Übersicht **„Schreibzugriff erteilen“** wählt (neue Zustimmung bei Google);
  nichts schlägt fehl, bis dahin sind die Kalender einfach nicht beschreibbar.

## Was es kann

- **Kalender:** alle Kalender des Kontos (`calendarList`, auch geteilte und abonnierte; gelöschte und ausgeblendete nicht) mit
  Name (eigene Umbenennung in Google gilt) und Farbe. Bei mehreren Konten steht das Konto in Klammern hinter dem Namen. Beschreibbar
  sind Kalender mit `accessRole` writer/owner bei einem Konto mit Schreibzugriff, alle anderen sind schreibgeschützt.
- **Termine lesen:** `events.list` mit `singleEvents=true` und Zeitfenster; Google löst Wiederholungen selbst auf, das Plugin reicht jede
  Instanz einzeln weiter (Schlüssel und UID = Ereignis-ID von Google). Der Kern fragt 30 Tage zurück bis 400 Tage voraus; es wird seitenweise
  gelesen (250 je Seite, höchstens 5000 Termine je Kalender und Abfrage; darüber wird gewarnt).
- **Termine schreiben:** `events.insert`, `events.patch` und `events.delete` (ohne Benachrichtigung von Gästen, `sendUpdates=none`).
  *Ganztägig* wird als Datum geschrieben (Ende exklusiv), *zeitgebunden* als RFC-3339-Zeitpunkt mit Offset (Google liest ihn als genau diesen
  Zeitpunkt, die Sommerzeit-Regeln der Anzeige liegen bei Google/HomeSphere). Beim Wechsel zwischen ganztägig und zeitgebunden werden die jeweils
  anderen Felder gelöscht; ein geleerter Ort oder eine geleerte Beschreibung wird bei Google entfernt.
  Nicht geschrieben werden **Wiederholungstermine** (jede Instanz einer Serie), Geburtstage, Fokuszeiten, Abwesenheiten und Arbeitsorte
  sowie abgesagte Termine; das meldet HomeSphere als „wiederkehrend“ bzw. „schreibgeschützt“.
- **Gleichzeitige Änderungen:** Vor Ändern und Löschen liest das Plugin den Termin und sendet `If-Match` mit dessen `etag`. Hat jemand ihn in der Zwischenzeit
  bei Google geändert, antwortet Google mit 412 und HomeSphere meldet „Der Termin wurde zwischenzeitlich geändert“ (der Kalender wird neu abgeglichen).
  Eine Änderung zwischen dem letzten Abgleich von HomeSphere und dem Klick lässt sich nicht erkennen, weil HomeSphere keine `etag`s speichert: dann
  gilt die Bearbeitung, und nur die vom Benutzer geänderten Felder werden überschrieben.
- **Ganztägige Termine** kommen als Datum (Ende exklusiv, wie bei Google), zeitgebundene mit Zeitzone/Offset als Zeitpunkt. Abgesagte Termine
  entfallen; Termine ohne Titel heißen „(Ohne Titel)“, Geburtstage „Geburtstag“, Fokuszeit/Abwesenheit „Beschäftigt“.
- **Mehrere Konten**, jedes mit eigenem Gerät „Google Kalender (name@gmail.com)“ und einem Konnektivitätssensor „Verbindung“.
- **Verbindungsüberwachung:** alle `poll_minutes` Minuten (Standard 5) wird die Kalenderliste je Konto geladen. Zwei Fehlschläge in Folge (ein
  abgelehnter Zugang sofort) machen den Sensor „nicht verfügbar“, jeweils mit einer einzigen Warnung im Log je Zustandswechsel. Ändert sich die
  Kalenderliste oder kehrt die Verbindung zurück, sagt das Plugin dem Kern Bescheid.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-Google-Calendar` eintragen. HomeSphere lädt das Paket des neuesten Releases für die eigene
Plattform (linux/amd64, linux/arm64 oder darwin/arm64), installiert es deaktiviert und sucht danach alle 6 Stunden nach neuen Releases. Die
Pakete sind nicht signiert: nur aus diesem Repo installieren.

**Voraussetzung:** HomeSphere ab Version 0.8.6 (OAuth-Weiterleitung der Plattform und beschreibbare Plugin-Kalender). Mit einem älteren Kern
funktioniert nur der Weg „Weitere Optionen“, und Termine lassen sich nicht eintragen.

## Einrichtung

### Warum ein eigener OAuth-Client?

Google erlaubt für Server ohne Browser den „Geräte-Ablauf“ (Device Flow), aber **nicht für Kalender-Bereiche**. Das Plugin nutzt deshalb den
**Autorisierungscode-Ablauf mit PKCE**. Ein gemeinsamer Client des Projekts würde eine Google-Überprüfung der App erfordern; mit dem eigenen Client
läuft alles im eigenen Google-Cloud-Projekt, kostenlos.

### 0. Öffentliche Adresse von HomeSphere setzen

Google schickt den Browser nach der Anmeldung an HomeSphere zurück und akzeptiert dafür nur **`https://`-Adressen mit Rechnernamen** (Ausnahme:
`localhost`/`127.0.0.1`, auch `http`). Trage deshalb unter **Verwaltung → Einstellungen → Apps → „Öffentliche Adresse der Plattform“** die Adresse
ein, unter der du HomeSphere im Browser öffnest, z. B. `https://home.example.org`. Ist sie nicht gesetzt, nutzt das Plugin die Adresse, unter der die Seite
gerade aufgerufen wurde, aber nur wenn sie `localhost` ist oder in den erlaubten Ursprüngen (`allowed_origins`) steht. Die Plugin-Seite zeigt Hinweise, wenn die Adresse
`http`, eine IP-Adresse oder nicht bestimmbar ist. Ohne https-Adresse bleibt „Weitere Optionen“.

### 1. OAuth-Client vom Typ „Webanwendung“ in der Google Cloud Console anlegen (einmalig)

1. [console.cloud.google.com](https://console.cloud.google.com) öffnen und ein **neues Projekt** anlegen (Name frei, z. B. „HomeSphere“).
2. **APIs & Dienste → Bibliothek → „Google Calendar API“ → Aktivieren.** (Ohne das meldet das Plugin „Die Google Calendar API ist im
   Cloud-Projekt nicht aktiviert“.)
3. **Google Auth Platform / OAuth-Zustimmungsbildschirm** einrichten: App-Name, Support- und Kontakt-E-Mail. Zielgruppe **Extern** (bei Google
   Workspace im eigenen Konto geht auch **Intern**: dann entfallen Testnutzer und Ablauf, aber nur Konten der eigenen Organisation).
4. **Datenzugriff / Bereiche:** diese Bereiche hinzufügen:
   - `https://www.googleapis.com/auth/calendar.events` (Termine lesen und schreiben)
   - `https://www.googleapis.com/auth/calendar.calendarlist.readonly` (Kalenderliste, Namen, Farben, Berechtigungen)
   
   (Wer nur lesen will, wählt beim Verbinden „Nur lesen“; dann fragt das Plugin `calendar.readonly` an, auch dieser Bereich darf eingetragen sein.)
5. **Wichtig, sonst hält die Anmeldung nur 7 Tage:** Solange die App den Status **„Testing“** hat, läuft der Refresh-Token nach 7 Tagen ab. Bei
   Zielgruppe „Extern“ deshalb **„App veröffentlichen“ (In production)** wählen. Für den Eigenbedarf ist keine Überprüfung nötig; beim Anmelden
   erscheint dann die Warnung „Google hat diese App nicht überprüft“ (→ *Erweitert → … öffnen*), und es sind bis zu 100 Konten möglich.
   (Wer im Status „Testing“ bleibt, muss das Konto jede Woche neu verbinden und die Konten als Testnutzer eintragen.)
6. **Clients → Client erstellen →** Anwendungstyp **„Webanwendung“**, Name frei. Unter **„Autorisierte Weiterleitungs-URIs“ → URI hinzufügen** die Adresse eintragen,
   die HomeSphere im Dialog anzeigt (und per „Kopieren“ in die Zwischenablage legt), **genau so**:
   `https://<deine-adresse>/api/v1/plugins/googlecalendar/oauth/callback`. „Autorisierte JavaScript-Quellen“ bleiben leer.
   Google zeigt **Client-ID** und **Client-Schlüssel** (Client Secret); beides notieren. (Ein Client vom Typ „Desktop-App“ gehört nur zu „Weitere Optionen“;
   „TV und Geräte mit begrenzter Eingabe“ funktioniert nicht.)
   Änderungen der Weiterleitungs-URIs wirken bei Google erst nach einigen Minuten; bis dahin meldet Google „redirect_uri_mismatch“.

### 2. Konto in HomeSphere verbinden

**Verwaltung → Geräte & Dienste → Integrationen → Gerät hinzufügen → „Google-Konto für den Kalender verbinden“.**

1. Client-ID und Client-Schlüssel eintragen. (Das Plugin speichert den Client **je Konto**; bei weiteren Konten gleicher Anmeldeart kann der Client eines
   bestehenden Kontos wiederverwendet oder unter „Anderen OAuth-Client verwenden“ ein anderer eingetragen werden.) Wer nur lesen will, setzt den Haken „Nur lesen“.
2. **„Mit Google anmelden“** klicken. HomeSphere fragt nach, ob die Google-Seite geöffnet werden soll, und öffnet sie in einem neuen Tab (Fallback: Adresse kopieren).
   Das Google-Konto wählen und den Zugriff erlauben. Wer die Kästchen einzeln abwählen kann, muss „Termine ansehen und bearbeiten“ angehakt lassen, sonst bleibt das Konto
   nur lesend (das Plugin speichert, was Google wirklich erteilt hat).
3. Google leitet den Browser an HomeSphere zurück (Adresse `…/oauth/callback`). HomeSphere prüft die Sitzung und den von ihm selbst vergebenen `state`, reicht Code und `state`
   an das Plugin weiter und zeigt die Plugin-Übersicht mit „Anmeldung abgeschlossen“. Der Dialog im ersten Tab meldet das Ergebnis ebenfalls („verbunden, N Kalender“).
4. Das Plugin tauscht den Code (PKCE) gegen die Zugangsdaten, liest die Kalenderliste, erkennt das Konto an seinem Hauptkalender und legt Gerät und Kalender an.
   Danach in HomeSphere unter **Verwaltung → Kalender → Quelle hinzufügen → Art „Plugin“** die Kalender übernehmen und das Recht „Bearbeiten“ vergeben.

Weitere Konten: dasselbe noch einmal. Ein Konto, das schon verbunden ist, wird dabei neu angemeldet (Ersatz des Tokens). Höchstens 10 Konten.

**Weitere Optionen (ohne https-Adresse):** „Anmeldung per eingefügter Adresse“ nutzt einen Client vom Typ **„Desktop-App“** und die Weiterleitung auf
`http://127.0.0.1:38519`. Der Browser landet dort auf einer Fehlerseite („Verbindung abgelehnt“, gewollt); die **komplette Adresse aus der Adressleiste** (mit `state=` und `code=`) wird in
den Dialog eingefügt. Der Code allein wird abgelehnt.

### Schreibzugriff nachträglich erteilen

Konten der Version 0.1.x (und mit „Nur lesen“ verbundene) zeigen in der **Übersichtsseite** (Verwaltung → Erweiterungen → Plugins → Google Kalender) in der Spalte „Zugriff“ den Wert „nur lesend“ und die
Schaltfläche **„Schreibzugriff erteilen“**. Sie startet eine neue Zustimmung bei Google mit dem Client und dem Weg (Web oder Loopback), mit dem das Konto verbunden wurde, und erweitert den Bereich.
Wählt man dabei ein anderes Google-Konto, bricht das Plugin mit „anderes Konto“ ab und lässt das gespeicherte unverändert.

Die **Übersichtsseite** listet die Konten nach E-Mail sortiert mit Status, Zugriff und Anzahl der Kalender und bietet **Entfernen**. Beim Entfernen widerruft das Plugin den Token bei Google (soweit
erreichbar), zieht das Gerät zurück und löscht den Token; dabei verschwindet auch der Client-Schlüssel dieses Kontos (andere Konten behalten ihren).

### Einstellungen

- `poll_minutes`: Intervall der Verbindungsprüfung je Konto, 1–60, Standard 5. Die Termine holt HomeSphere bei Bedarf selbst, dieses Intervall steuert nur
  die Statusanzeige und wie schnell Änderungen der Kalenderliste ankommen.

## Sicherheit

- Das Google-Passwort wird nie eingegeben. Der **Refresh-Token** und der **Client-Schlüssel** (beide je Konto) liegen im Datenverzeichnis des Plugins in `accounts.json`
  (atomar geschrieben, Rechte `0600`) und nie in Logs, Fehlern, Zuständen oder Aktionsergebnissen (per Test geprüft). Ein Sicherungsbild des Datenverzeichnisses enthält diese Daten.
  Gespeichert wird auch der von Google erteilte Bereich und der Anmeldeweg des Kontos.
- Zugriffstokens (1 Stunde gültig) bleiben nur im Speicher. Die Anmeldesitzung (PKCE-Verifier, `state`) lebt höchstens 10 Minuten im Speicher; die Seite bekommt nur eine zufällige
  Sitzungskennung. Beim Web-Weg vergibt die **Plattform** den `state` (an Admin-Sitzung und Plugin gebunden, einmalig) und weist fremde oder wiederholte Rückrufe ab, bevor das Plugin sie sieht; das Plugin
  ordnet ihn zusätzlich der gestarteten Anmeldung zu. Der Code ist einmalig. Die Rücksprungadresse muss die Plattform-Adresse dieses Plugins sein (https, `localhost` und `127.0.0.1` auch http).
- Der Schreibzugriff beschränkt sich auf Termine (`calendar.events`); das Plugin kann keine Kalender anlegen oder löschen und nicht auf Kontakte, Mails oder Drive zugreifen.
  Geschrieben wird nur, wenn HomeSphere es anfordert (Stufe „Bearbeiten“ des Benutzers auf dem Kalender), ohne Benachrichtigung von Gästen.
- Alle Anfragen haben Zeitgrenzen und Größenlimits (8 MiB), TLS wird geprüft, Weiterleitungen werden nicht verfolgt. Das Plugin öffnet keinen Port.
- Die Plugin-Seiten laufen in der abgeschotteten Ansicht (kein Formular-Versand, keine eigenen Abrufe, Texte und Aktionen über die Schnittstelle von HomeSphere; die Google-Seite
  öffnet HomeSphere über `openExternal` nach Bestätigung) und sind nur für Administratoren.

## Docker

Das Plugin braucht nur ausgehendes HTTPS zu `accounts.google.com`, `oauth2.googleapis.com` und `www.googleapis.com`. Host-Netzwerk ist **nicht** nötig (es gibt keine
Geräteerkennung im LAN). Das Datenverzeichnis muss auf einem Volume liegen, sonst gehen die Konten beim Neuanlegen des Containers verloren. Der Browser, mit dem man sich anmeldet,
muss HomeSphere unter der eingetragenen Adresse erreichen (für den Rücksprung); Google selbst muss HomeSphere nicht erreichen.

## Was geprüft ist und was nicht

- **Geprüft (automatische Tests gegen einen lokalen Google-Nachbau):** Anmeldung beider Wege mit PKCE und allen Fehlerzweigen (falscher Code, falscher Client, `access_denied`,
  fremder oder fehlender `state`, abgelaufene Sitzung, zweiter Rückruf, kein Refresh-Token, ungültige Rücksprungadresse), Bereichs-Erweiterung (Altkonto, Web und Loopback, falsches Konto), Speicherung des erteilten
  Bereichs, Token-Erneuerung, seitenweise Terminabfrage, Abbildung von Terminen, Anlegen/Ändern/Löschen (ganztägig und zeitgebunden, Wechsel dazwischen, Leeren von Feldern, Rollen reader/writer/owner,
  Wiederholungen, Geburtstage, `etag`/412, 401 mit Erneuerung, 403, 404/410), Fehlerabbildung, mehrere Konten, Persistenz, Entfernen, keine Geheimnisse in Logs und Ergebnissen,
  Regeln der Seite für die abgeschottete Ansicht, Texte de/en.
- **Nicht gegen das echte Google geprüft:** Es gab keinen Zugriff auf ein Google-Konto. Endpunkte, Parameter und Fehlercodes folgen der Google-Dokumentation. Zu prüfen
  bleiben insbesondere: das Verhalten des Zustimmungsbildschirms ohne Überprüfung, ob `prompt=consent` immer einen Refresh-Token liefert, ob `PATCH` mit `null` Ort und Beschreibung löscht, ob Google
  RFC-3339-Zeiten mit Offset ohne `timeZone` bei zeitgebundenen Einzelterminen wie erwartet speichert, das genaue Verhalten bei Terminen mit Gästen/Organisator (Google antwortet dann mit 403,
  das Plugin meldet „schreibgeschützt“) und die Lebensdauer des Tokens je nach Kontotyp.
- Annahme: Der Hauptkalender des Kontos (`primary`) hat als ID die E-Mail-Adresse; sie dient als Kontoname.

## Grenzen

- Wiederholungstermine, Geburtstage, Fokuszeit, Abwesenheit und Arbeitsorte lassen sich nicht ändern; Teilnehmer, Erinnerungen, Anhänge und Videokonferenz-Links werden weder gelesen noch geschrieben (Beschreibung und Ort schon).
- Kalender-Auswahl (welche Kalender sichtbar sind) trifft HomeSphere; das Plugin meldet alle Kalender des Kontos außer gelöschten und ausgeblendeten.
- Die Farbe ist die Kalenderfarbe, nicht die einzelner Termine.
- Google-Kontingente (Calendar API) gelten pro Cloud-Projekt; bei Überschreitung meldet das Plugin „Google begrenzt die Anfragen gerade“ und versucht es später erneut.
- Das Zeitfenster bestimmt der Kern (30 Tage zurück bis 400 Tage voraus).

## Entwicklung

```
make build                                  # plugin/plugin-googlecalendar
go vet ./... && CGO_ENABLED=0 go test -race ./...
make check SMARTHOME=/pfad/zu/smarthome     # Paket mit market pack prüfen
make package SMARTHOME=/pfad/zu/smarthome   # Pakete in dist/
```

`go.work` (nicht eingecheckt) bindet das SDK aus dem HomeSphere-Checkout ein (es braucht `CalendarWriter` und die Schreib-Operationen, also den Stand ab 0.8.6). Ein Release entsteht durch einen Tag
`v<version>` (gleich der Version in `plugin/plugin.yaml`); der Workflow baut gegen HomeSphere `v0.8.6`.

## Logo

Das Logo (`plugin/ui/logo.svg`) stammt von [Simple Icons](https://simpleicons.org) (CC0). Die Marke gehört ihrem jeweiligen Inhaber; die Nutzung des Logos bedeutet keine Verbindung zum Inhaber.
