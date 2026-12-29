# Example Company

A complete directory of an invented company, Örnek Teknoloji A.Ş., for tests and demonstrations. It has 9 departments, 30 people, 5 service accounts, 19 groups of people, 9 groups of the Linux servers, 8 devices and 3 offices.

All people, telephone numbers and addresses are invented. The passwords are public test data. Never load this directory into a server that other people can reach.

## Files

| File           | Content                                                       |
|----------------|---------------------------------------------------------------|
| `company.ldif` | All 87 entries with their passwords in plain text             |
| `acl.yaml`     | Access rules that give each department and service its rights |

## Load

The server must run with the base DN `dc=example,dc=com`. The command needs the OpenLDAP client tools.

```bash
scripts/company.sh load      # Load all entries
scripts/company.sh verify    # Log in with every account
```

`LDAP_URL`, `ADMIN_DN` and `ADMIN_PASSWORD` select another server or administrator. The defaults are those of `docker-compose.yml`.

`acl.yaml` is not loaded. To use it, set `aclFile` to its path or copy it over the ACL file of the server.

## Tree

```
dc=example,dc=com
├── ou=users
│   ├── ou=management
│   ├── ou=engineering
│   ├── ou=information-technology
│   ├── ou=human-resources
│   ├── ou=finance
│   ├── ou=sales
│   ├── ou=marketing
│   ├── ou=support
│   └── ou=operations
├── ou=groups
│   └── ou=unix
├── ou=services
├── ou=devices
└── ou=locations
```

## Administrator

| DN                           | Password | Source                      |
|------------------------------|----------|-----------------------------|
| `cn=admin,dc=example,dc=com` | `admin`  | `docker-single/config.yaml` |

## People

The DN of a person is `uid=<uid>,ou=<department>,ou=users,dc=example,dc=com`.

| Name          | uid             | Title                       | Department             | Password                 | State    |
|---------------|-----------------|-----------------------------|------------------------|--------------------------|----------|
| Elif Aydın    | `elif.aydin`    | Genel Müdür                 | management             | `Safir-Kaktus-9479!`     | active   |
| Murat Kaya    | `murat.kaya`    | Teknoloji Direktörü         | management             | `Obsidyen-Kestane-9012!` | active   |
| Zeynep Demir  | `zeynep.demir`  | Mali İşler Direktörü        | management             | `Kervan-Lavanta-7811!`   | active   |
| Can Yıldız    | `can.yildiz`    | Yazılım Geliştirme Müdürü   | engineering            | `Ceviz-Fener-3373!`      | active   |
| Ayşe Çelik    | `ayse.celik`    | Kıdemli Backend Geliştirici | engineering            | `Pusula-Tufan-4672!`     | active   |
| Emre Şahin    | `emre.sahin`    | Backend Geliştirici         | engineering            | `Volkan-Safir-4549!`     | active   |
| Deniz Arslan  | `deniz.arslan`  | Frontend Geliştirici        | engineering            | `Liman-Yakut-1510!`      | active   |
| Burak Koç     | `burak.koc`     | Mobil Geliştirici           | engineering            | `Yelken-Rota-7074!`      | active   |
| Selin Öztürk  | `selin.ozturk`  | Test Mühendisi              | engineering            | `Pusula-Marti-3101!`     | active   |
| Kaan Aksoy    | `kaan.aksoy`    | DevOps Mühendisi            | engineering            | `Poyraz-Fener-4512!`     | active   |
| Ece Polat     | `ece.polat`     | Yazılım Stajyeri            | engineering            | `Pusula-Kumsal-6493!`    | active   |
| Onur Tekin    | `onur.tekin`    | Bilgi Teknolojileri Müdürü  | information-technology | `Poyraz-Vadi-3556!`      | active   |
| Gizem Kurt    | `gizem.kurt`    | Sistem Yöneticisi           | information-technology | `Kestane-Fener-1620!`    | active   |
| Tolga Acar    | `tolga.acar`    | Yardım Masası Uzmanı        | information-technology | `Obsidyen-Fener-3379!`   | active   |
| Pınar Erdem   | `pinar.erdem`   | İnsan Kaynakları Müdürü     | human-resources        | `Yakut-Bulut-4494!`      | active   |
| Berk Güneş    | `berk.gunes`    | İnsan Kaynakları Uzmanı     | human-resources        | `Marti-Kumsal-5480!`     | active   |
| Hakan Bulut   | `hakan.bulut`   | Muhasebe Müdürü             | finance                | `Nergis-Liman-5490!`     | active   |
| Nazlı Uçar    | `nazli.ucar`    | Muhasebe Uzmanı             | finance                | `Yakut-Vadi-5578!`       | active   |
| Serkan Toprak | `serkan.toprak` | Satış Müdürü                | sales                  | `Kumsal-Volkan-1451!`    | active   |
| Derya Ateş    | `derya.ates`    | Kurumsal Müşteri Yöneticisi | sales                  | `Yelken-Vadi-5555!`      | active   |
| Umut Çetin    | `umut.cetin`    | Satış Temsilcisi            | sales                  | `Vadi-Sedir-4302!`       | active   |
| İrem Doğan    | `irem.dogan`    | Satış Temsilcisi            | sales                  | `Pusula-Sedir-3369!`     | active   |
| Volkan Eren   | `volkan.eren`   | Satış Temsilcisi            | sales                  | `Zambak-Mercan-3999!`    | disabled |
| Melis Kaplan  | `melis.kaplan`  | Pazarlama Müdürü            | marketing              | `Nergis-Yakut-5342!`     | active   |
| Arda Yalçın   | `arda.yalcin`   | İçerik Uzmanı               | marketing              | `Safir-Pusula-4188!`     | active   |
| Cem Özkan     | `cem.ozkan`     | Müşteri Destek Müdürü       | support                | `Vadi-Kaktus-3375!`      | active   |
| Buse Keskin   | `buse.keskin`   | Destek Uzmanı               | support                | `Zirve-Safir-9668!`      | active   |
| Okan Sarı     | `okan.sari`     | Destek Uzmanı               | support                | `Marti-Ceviz-5076!`      | active   |
| Levent Duman  | `levent.duman`  | Operasyon Müdürü            | operations             | `Yakut-Kumsal-6310!`     | active   |
| Sibel Taş     | `sibel.tas`     | Lojistik Uzmanı             | operations             | `Irmak-Orman-1337!`      | active   |

## Service Accounts

| DN                                             | Purpose                                      | Password                |
|------------------------------------------------|----------------------------------------------|-------------------------|
| `cn=mail-relay,ou=services,dc=example,dc=com`  | Looks up mail addresses                      | `Zambak-Tufan-7292!`    |
| `cn=gitlab,ou=services,dc=example,dc=com`      | Logs in developers to the source code server | `Pusula-Liman-7866!`    |
| `cn=vpn-gateway,ou=services,dc=example,dc=com` | Checks the VPN users                         | `Mercan-Rota-4177!`     |
| `cn=backup,ou=services,dc=example,dc=com`      | Runs the nightly directory export            | `Obsidyen-Zambak-3829!` |
| `cn=monitoring,ou=services,dc=example,dc=com`  | Checks that the directory answers            | `Vadi-Pusula-9799!`     |

## Groups

Each department has two groups with its name. `cn=<department>,ou=groups` lists its people by DN (`groupOfNames`, with `businessCategory: department` for the web panel), and `cn=<department>,ou=unix,ou=groups` holds the number and the login names for file permissions on the Linux servers (`posixGroup`, `gidNumber` 2001 to 2009). RFC 2307 does not allow one entry to be both. The other groups are:

| Group              | Purpose                                          | Members |
|--------------------|--------------------------------------------------|---------|
| `all-staff`        | Every active employee                            | 29      |
| `managers`         | Everyone who leads a team                        | 12      |
| `directory-admins` | Administrators of servers and directory          | 3       |
| `vpn-users`        | Remote access                                    | 19      |
| `developers`       | Write access to the source code                  | 7       |
| `erp-users`        | Accounting and stock system                      | 5       |
| `crm-users`        | Customer system                                  | 9       |
| `project-atlas`    | New customer portal                              | 6       |
| `project-boreas`   | Mobile application                               | 5       |
| `intranet-editors` | Writes the intranet, holds the group `marketing` | 2       |

A group gives no rights in the directory itself, because an access rule names a DN and not a group. Applications read the groups.

## Access Rules in `acl.yaml`

| Who                     | Rights                                                                                |
|-------------------------|---------------------------------------------------------------------------------------|
| Information technology  | Set passwords, disable, enable and unlock the accounts of people                      |
| Human resources         | Change title, department, manager, office and telephone numbers of people             |
| Every person            | Read the directory without private numbers, change the own mobile number and password |
| `mail-relay`            | Read only names and mail addresses of people                                          |
| `monitoring`            | Read only the base entry                                                              |
| `backup`                | Read everything except passwords                                                      |
| `gitlab`, `vpn-gateway` | Read names, mail addresses and groups                                                 |
| Anonymous               | Nothing                                                                               |
