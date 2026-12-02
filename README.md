# HSP-Google-Calendar

Google-Kalender-Plugin für HomeSphere. Es zeigt die Kalender eines oder mehrerer Google-Konten im Kalender von HomeSphere an
(**nur lesend**). Plugin-ID: `googlecalendar`, Name „Google Kalender“ / „Google Calendar“. Es nutzt die Google Calendar API v3 und
meldet sich per OAuth an; Passwörter von Google sieht das Plugin nie.

> **Hinweis ohne dieses Plugin:** Wer nur Termine lesen will, braucht das Plugin nicht zwingend. In Google Kalender gibt es unter
> *Einstellungen → Kalender integrieren → „Geheime Adresse im iCal-Format“* eine private ICS-Adresse; sie lässt sich in HomeSphere
> direkt als ICS-Kalender eintragen. Das Plugin lohnt sich, wenn man ohne geheime Adressen arbeiten will, mehrere Konten und alle
> Kalender eines Kontos auf einmal möchte (auch geteilte), Farben der Kalender übernehmen will und eine Verbindungsanzeige je Konto braucht.

## Was es kann

- **Kalender:** alle Kalender des Kontos (`calendarList`, auch geteilte und abonnierte; gelöschte und ausgeblendete nicht) mit
  Name (eigene Umbenennung in Google gilt) und Farbe. Bei mehreren Konten steht das Konto in Klammern hinter dem Namen.
- **Termine:** `events.list` mit `singleEvents=true` und Zeitfenster; Google löst Wiederholungen selbst auf, das Plugin reicht jede
  Instanz einzeln weiter (Schlüssel = Instanz-ID, stabil über Abfragen). Der Kern fragt 30 Tage zurück bis 400 Tage voraus; es wird seitenweise
  gelesen (250 je Seite, höchstens 5000 Termine je Kalender und Abfrage; darüber wird gewarnt).
- **Ganztägige Termine** kommen als Datum (Ende exklusiv, wie bei Google), zeitgebundene mit Zeitzone/Offset als Zeitpunkt. Abgesagte Termine
  entfallen; Termine ohne Titel heißen „(Ohne Titel)“, Geburtstage „Geburtstag“, Fokuszeit/Abwesenheit „Beschäftigt“.
- **Mehrere Konten**, jedes mit eigenem Gerät „Google Kalender (name@gmail.com)“ und einem Konnektivitätssensor „Verbindung“.
- **Verbindungsüberwachung:** alle `poll_minutes` Minuten (Standard 5) wird die Kalenderliste je Konto geladen. Zwei Fehlschläge in Folge (ein
  abgelehnter Zugang sofort) machen den Sensor „nicht verfügbar“, jeweils mit einer einzigen Warnung im Log je Zustandswechsel. Ändert sich die
  Kalenderliste oder kehrt die Verbindung zurück, sagt das Plugin dem Kern Bescheid.

Schreibzugriff (Termine anlegen/ändern/löschen) gibt es nicht: Das SDK reserviert die Operationen, der Kern sendet sie noch nicht, und das Plugin
fragt deshalb nur den Lese-Bereich `calendar.readonly` an.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-Google-Calendar` eintragen. HomeSphere lädt das Paket des neuesten Releases für die eigene
Plattform (linux/amd64, linux/arm64 oder darwin/arm64), installiert es deaktiviert und sucht danach alle 6 Stunden nach neuen Releases. Die
Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

### Warum ein eigener OAuth-Client?

Google erlaubt für Server ohne Browser den „Geräte-Ablauf“ (Device Flow), aber **nicht für Kalender-Bereiche**: Dort sind nur `openid`, `email`,
`profile`, `drive.appdata`, `drive.file` und die YouTube-Bereiche zugelassen (Stand der Google-Dokumentation „OAuth 2.0 for TV and Limited-Input
Device Applications“). Das Plugin nutzt deshalb den **Autorisierungscode-Ablauf mit PKCE und Loopback-Weiterleitung** mit einem selbst
angelegten Client vom Typ „Desktop-App“. Ein gemeinsamer Client des Projekts würde eine Google-Überprüfung der App erfordern; mit dem eigenen Client
läuft alles im eigenen Google-Cloud-Projekt, kostenlos.

### 1. OAuth-Client in der Google Cloud Console anlegen (einmalig)

1. [console.cloud.google.com](https://console.cloud.google.com) öffnen und ein **neues Projekt** anlegen (Name frei, z. B. „HomeSphere“).
2. **APIs & Dienste → Bibliothek → „Google Calendar API“ → Aktivieren.** (Ohne das meldet das Plugin „Die Google Calendar API ist im
   Cloud-Projekt nicht aktiviert“.)
3. **Google Auth Platform / OAuth-Zustimmungsbildschirm** einrichten: App-Name, Support- und Kontakt-E-Mail. Zielgruppe **Extern** (bei Google
   Workspace im eigenen Konto geht auch **Intern**: dann entfallen Testnutzer und Ablauf, aber nur Konten der eigenen Organisation).
4. **Datenzugriff / Bereiche:** den Bereich `https://www.googleapis.com/auth/calendar.readonly` hinzufügen.
5. **Wichtig, sonst hält die Anmeldung nur 7 Tage:** Solange die App den Status **„Testing“** hat, läuft der Refresh-Token nach 7 Tagen ab. Bei
   Zielgruppe „Extern“ deshalb **„App veröffentlichen“ (In production)** wählen. Für den Eigenbedarf ist keine Überprüfung nötig; beim Anmelden
   erscheint dann die Warnung „Google hat diese App nicht überprüft“ (→ *Erweitert → … öffnen*), und es sind bis zu 100 Konten möglich.
   (Wer im Status „Testing“ bleibt, muss das Konto jede Woche neu verbinden und die Konten als Testnutzer eintragen.)
6. **Clients → Client erstellen →** Anwendungstyp **„Desktop-App“**, Name frei. Google zeigt **Client-ID** und **Client-Schlüssel** (Client Secret);
   beides in die Zwischenablage nehmen. (Ein Client vom Typ „Webanwendung“ oder „TV und Geräte mit begrenzter Eingabe“ funktioniert nicht.)

### 2. Konto in HomeSphere verbinden

**Verwaltung → Geräte & Dienste → Integrationen → Gerät hinzufügen → „Google-Konto für den Kalender verbinden“.**

1. Client-ID und Client-Schlüssel eintragen und **Anmeldung starten**. Das Plugin speichert den Client **je Konto**; bei weiteren Konten kann der Client eines bestehenden Kontos wiederverwendet oder unter „Anderen OAuth-Client verwenden“ ein anderer eingetragen werden, ohne dass ein bestehendes Konto seinen Client verliert.
2. Die angezeigte Adresse **kopieren** und in einem Browser öffnen, in dem das Google-Konto angemeldet ist (das kann ein beliebiger Rechner sein; er
   braucht keine Verbindung zu HomeSphere). Den Lesezugriff erlauben.
3. Der Browser leitet danach auf `http://127.0.0.1:38519/?state=…&code=…` um. Dort lauscht niemand, es erscheint eine Fehlerseite („Verbindung
   abgelehnt“) – das ist gewollt. Die **komplette Adresse aus der Adressleiste** kopieren, ins Feld einfügen und **Konto verbinden**. Der Code allein
   wird bewusst abgelehnt: Die Adresse muss die Kennung (`state`) dieser Anmeldung enthalten.
4. Das Plugin tauscht den Code gegen die Zugangsdaten, liest die Kalenderliste, erkennt das Konto an seinem Hauptkalender und legt Gerät und Kalender an.

Weitere Konten: dasselbe noch einmal (mit dem anderen Konto im Browser). Ein Konto, das schon verbunden ist, wird dabei neu angemeldet (Ersatz des Tokens).
Höchstens 10 Konten.

Die **Übersichtsseite** (Verwaltung → Erweiterungen → Plugins → Google Kalender) listet die Konten nach E-Mail sortiert mit Status und Anzahl der Kalender
und bietet **Entfernen**. Beim Entfernen widerruft das Plugin den Token bei Google (soweit erreichbar), zieht das Gerät zurück und löscht den Token;
dabei verschwindet auch der Client-Schlüssel dieses Kontos (andere Konten behalten ihren).

### Einstellungen

- `poll_minutes`: Intervall der Verbindungsprüfung je Konto, 1–60, Standard 5. Die Termine holt HomeSphere bei Bedarf selbst, dieses Intervall steuert nur
  die Statusanzeige und wie schnell Änderungen der Kalenderliste ankommen.

## Sicherheit

- Das Google-Passwort wird nie eingegeben. Der **Refresh-Token** und der **Client-Schlüssel** (beide je Konto) liegen im Datenverzeichnis des Plugins in `accounts.json`
  (atomar geschrieben, Rechte `0600`) und nie in Logs, Fehlern, Zuständen oder Aktionsergebnissen (per Test geprüft). Der Client-Schlüssel eines
  „Desktop-App“-Clients gilt bei Google nicht als vertraulich im strengen Sinn, wird aber trotzdem wie ein Geheimnis behandelt. Ein Sicherungsbild des
  Datenverzeichnisses enthält diese Daten.
- Zugriffstokens (1 Stunde gültig) bleiben nur im Speicher. Die Anmeldesitzung (PKCE-Verifier, `state`) lebt höchstens 10 Minuten im Speicher; die
  Seite bekommt nur eine zufällige Sitzungskennung. Der `state` ist Pflicht und wird geprüft (nur die komplette Adresse dieser Anmeldung wird akzeptiert), der Code ist einmalig. Dateien der Version 0.1.0 (ein Client für alle Konten) werden beim Laden auf Clients je Konto umgestellt.
- Alle Anfragen haben Zeitgrenzen und Größenlimits (8 MiB), TLS wird geprüft, Weiterleitungen werden nicht verfolgt. Es wird nur der Lese-Bereich
  `calendar.readonly` angefragt. Das Plugin öffnet keinen Port.
- Die Plugin-Seiten laufen in der abgeschotteten Ansicht (kein Formular-Versand, keine eigenen Abrufe, Texte und Aktionen über die Schnittstelle von HomeSphere) und
  sind nur für Administratoren.

## Docker

Das Plugin braucht nur ausgehendes HTTPS zu `accounts.google.com`, `oauth2.googleapis.com` und `www.googleapis.com`. Host-Netzwerk ist **nicht** nötig (es gibt keine
Geräteerkennung im LAN). Das Datenverzeichnis muss auf einem Volume liegen, sonst gehen die Konten beim Neuanlegen des Containers verloren.

## Was geprüft ist und was nicht

- **Geprüft (automatische Tests gegen einen lokalen Google-Nachbau):** Anmeldeablauf mit PKCE und allen Fehlerzweigen (falscher Code, falscher Client, abgelehnt,
  fehlender oder fremder `state` (auch bloßer Code), abgelaufene Sitzung, kein Refresh-Token), Token-Erneuerung (abgelaufen, von Google abgelehnt → neu holen, widerrufen → `auth_failed`), Seitenweise
  Terminabfrage, Abbildung von Terminen/Ganztägigem/Wiederholungen/Farben/Titeln, mehrere Konten, Persistenz (Neustart, Rechte `0600`), Entfernen mit Widerruf, Zustandswechsel mit je
  einer Warnung, keine Geheimnisse in Logs/Ergebnissen, Regeln der Seite für die abgeschottete Ansicht, Texte de/en.
- **Nicht gegen das echte Google geprüft:** Es gab keinen Zugriff auf ein Google-Konto. Die Abläufe (Endpunkte, Parameter, Fehlercodes) folgen der Google-Dokumentation. Zu prüfen
  bleiben insbesondere das Verhalten des Zustimmungsbildschirms im Status „In production“ ohne Überprüfung, ob `prompt=consent` immer einen Refresh-Token liefert und die
  Lebensdauer des Tokens je nach Kontotyp (Google Workspace kann Sitzungsdauern für OAuth-Apps begrenzen; dann kommt `auth_failed` und das Konto muss neu verbunden werden).
- Annahme: Der Hauptkalender des Kontos (`primary`) hat als ID die E-Mail-Adresse; sie dient als Kontoname.

## Grenzen

- Nur lesend; Termine werden in HomeSphere nicht angelegt, geändert oder gelöscht.
- Kalender-Auswahl (welche Kalender sichtbar sind) trifft HomeSphere; das Plugin meldet alle Kalender des Kontos außer gelöschten und ausgeblendeten.
- Die Farbe ist die Kalenderfarbe, nicht die einzelner Termine. Teilnehmer, Erinnerungen, Anhänge und Videokonferenz-Links werden nicht übernommen (Beschreibung und Ort schon).
- Google-Kontingente (Calendar API) gelten pro Cloud-Projekt; bei Überschreitung meldet das Plugin „Google begrenzt die Anfragen gerade“ und versucht es später erneut.
- Das Zeitfenster bestimmt der Kern (30 Tage zurück bis 400 Tage voraus).

## Entwicklung

```
make build                                  # plugin/plugin-googlecalendar
go vet ./... && CGO_ENABLED=0 go test -race ./...
make check SMARTHOME=/pfad/zu/smarthome     # Paket mit market pack prüfen
make package SMARTHOME=/pfad/zu/smarthome   # Pakete in dist/
```

`go.work` (nicht eingecheckt) bindet das SDK aus dem HomeSphere-Checkout ein. Ein Release entsteht durch einen Tag `v<version>` (gleich der Version in
`plugin/plugin.yaml`); der Workflow baut gegen HomeSphere `v0.8.2`.
