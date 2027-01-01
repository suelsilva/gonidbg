package emulator

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
)

// The applications in a phone. Those of the system are always there; of the others each
// owner has some, and they come, are updated and go as the days pass. As with the battery
// (habits.go), nothing is kept: each is worked out from the owner, the application and the
// date. Which there are and how many have each is estimated, from what is popular in Brazil.

// everyPhone has these from Google.
var everyPhone = words(`com.android.chrome com.android.vending com.google.android.apps.maps com.google.android.apps.messaging com.google.android.apps.photos
	com.google.android.apps.docs com.google.android.apps.tachyon com.google.android.apps.youtube.music com.google.android.calendar com.google.android.gm com.google.android.gms
	com.google.android.googlequicksearchbox com.google.android.gsf com.google.android.inputmethod.latin com.google.android.providers.media.module
	com.google.android.webview com.google.android.youtube android com.android.settings com.android.systemui com.android.phone com.android.providers.telephony
	com.android.providers.contacts com.android.providers.settings com.android.providers.downloads com.android.shell com.android.bluetooth`)

// hasNoIcon are those of the system that nobody opens.
var hasNoIcon = setOf(`android com.google.android.gms com.google.android.gsf com.google.android.inputmethod.latin com.google.android.providers.media.module
	com.google.android.webview com.android.systemui com.android.phone com.android.providers.telephony com.android.providers.contacts com.android.providers.settings
	com.android.providers.downloads com.android.shell com.android.bluetooth com.sec.android.app.launcher com.samsung.android.honeyboard com.osp.app.signin
	com.motorola.launcher3 com.motorola.ccc.notification com.motorola.genie com.motorola.dolby.dolbyui com.miui.home com.xiaomi.account com.google.android.apps.nexuslauncher`)

// makersApps are what each maker adds.
var makersApps = map[string][]string{
	"samsung": words(`com.sec.android.app.launcher com.sec.android.app.camera com.sec.android.gallery3d com.sec.android.app.clockpackage com.sec.android.app.myfiles
		com.sec.android.app.popupcalculator com.sec.android.app.samsungapps com.samsung.android.app.notes com.samsung.android.calendar com.samsung.android.dialer
		com.samsung.android.honeyboard com.samsung.android.messaging com.samsung.android.lool com.samsung.android.themestore com.samsung.android.spay com.osp.app.signin`),
	"motorola": words(`com.motorola.launcher3 com.motorola.camera3 com.motorola.dolby.dolbyui com.motorola.help com.motorola.moto com.motorola.ccc.notification
		com.motorola.genie com.google.android.dialer com.google.android.contacts com.google.android.deskclock com.google.android.calculator com.google.android.apps.nbu.files`),
	"xiaomi": words(`com.miui.home com.android.camera com.miui.gallery com.miui.securitycenter com.miui.player com.miui.calculator com.android.deskclock com.mi.globalbrowser
		com.xiaomi.mipicks com.xiaomi.account com.google.android.dialer com.google.android.contacts com.miui.notes com.android.fileexplorer`),
	"google": words(`com.google.android.apps.nexuslauncher com.google.android.GoogleCamera com.google.android.dialer com.google.android.contacts com.google.android.deskclock
		com.google.android.calculator com.google.android.apps.nbu.files com.google.android.apps.recorder com.google.android.apps.wallpaper com.google.android.apps.safetyhub`),
}

// popular are what owners install, with how many of them have each at a time. Every name is
// that of an application in Google Play in Brazil. The first six follow surveys (Panorama
// Mobile Time/Opinion Box, 2023 to 2026); the others are estimated, from which are most
// downloaded there (AppMagic, by Mobile Time) and which the store shows first.
var popular = []struct {
	name string
	part float64
}{
	{"com.whatsapp", 0.98}, {"com.instagram.android", 0.92}, {"com.facebook.katana", 0.74}, {"com.zhiliaoapp.musically", 0.54}, {"com.kwai.video", 0.3},
	{"com.instagram.barcelona", 0.22}, {"com.facebook.orca", 0.5}, {"org.telegram.messenger", 0.4}, {"com.pinterest", 0.34},
	{"com.twitter.android", 0.18}, {"com.whatsapp.w4b", 0.18}, {"com.discord", 0.13}, {"com.linkedin.android", 0.2}, {"com.snapchat.android", 0.08},
	{"com.reddit.frontpage", 0.07}, {"com.locket.Locket", 0.04}, {"com.facebook.lite", 0.09}, {"com.zhiliaoapp.musically.go", 0.05},
	{"com.tinder", 0.07}, {"com.badoo.mobile", 0.04}, {"com.shopee.br", 0.6}, {"com.mercadolibre", 0.6}, {"com.einnovation.temu", 0.28},
	{"com.zzkko", 0.32}, {"com.luizalabs.mlapp", 0.28}, {"com.amazon.mShop.android.shopping", 0.32}, {"com.alibaba.aliexpresshd", 0.2},
	{"com.schibsted.bomnegocio.androidApp", 0.18}, {"com.novapontocom.casasbahia", 0.12}, {"com.b2w.americanas", 0.12}, {"br.com.meliuz", 0.09},
	{"com.boticario.mobile", 0.09}, {"br.com.netshoes.app", 0.08}, {"br.com.sbf.centauro", 0.06}, {"br.com.riachuelo.app", 0.08},
	{"br.com.cea.appb2c", 0.06}, {"br.com.lojasrenner", 0.09}, {"com.artech.eaplic.havan", 0.06}, {"br.com.enjoei.app", 0.05},
	{"br.com.carrefour", 0.07}, {"br.com.atacadao.b2c.app", 0.07}, {"com.assai.app", 0.06}, {"com.nu.production", 0.64},
	{"com.mercadopago.wallet", 0.44}, {"com.picpay", 0.38}, {"br.com.gabba.Caixa", 0.3}, {"br.gov.caixa.tem", 0.32}, {"com.itau", 0.26},
	{"br.com.bb.android", 0.24}, {"com.bradesco", 0.22}, {"com.santander.app", 0.18}, {"br.com.intermedium", 0.24}, {"com.c6bank.app", 0.18},
	{"br.com.serasaexperian.consumidor", 0.34}, {"com.google.android.apps.walletnfcrel", 0.26}, {"io.cloudwalk.infinitepaydash", 0.09},
	{"com.binance.dev", 0.05}, {"com.transferwise.android", 0.04}, {"br.com.uol.ps.myaccount", 0.17}, {"br.com.neon", 0.11},
	{"br.com.sicredi.app", 0.05}, {"br.com.digio", 0.05}, {"com.paypal.android.p2pmobile", 0.06}, {"br.gov.meugovbr", 0.66},
	{"br.gov.dataprev.carteiradigital", 0.36}, {"br.gov.serpro.cnhe", 0.34}, {"br.gov.datasus.cnsdigital", 0.3}, {"br.gov.dataprev.meuinss", 0.26},
	{"br.gov.caixa.fgts.trabalhador", 0.28}, {"br.jus.tse.eleitoral.etitulo", 0.34}, {"br.gov.caixa.superapp", 0.06},
	{"br.gov.caixa.loterias.apostas", 0.08}, {"br.com.gringo", 0.08}, {"com.ubercab", 0.54}, {"com.taxis99", 0.48}, {"br.com.brainweb.ifood", 0.54},
	{"sinet.startup.inDriver", 0.11}, {"com.waze", 0.27}, {"com.tranzmate", 0.08}, {"com.cerveceriamodelo.modelonow", 0.13},
	{"com.sankuai.sailor.afooddelivery", 0.09}, {"com.grability.rappi", 0.07}, {"com.vanuatu.aiqfome", 0.06}, {"com.mcdo.mcdonalds", 0.18},
	{"burgerking.com.br.appandroid", 0.11}, {"com.booking", 0.11}, {"com.airbnb.android", 0.1}, {"com.gm.decolar", 0.08}, {"com.clickbus.mobile", 0.08},
	{"com.comuto", 0.07}, {"br.com.voeazul", 0.06}, {"br.com.edeploy.gol.checkin.activities", 0.06}, {"br.com.livelo.app", 0.07},
	{"com.netflix.mediaclient", 0.42}, {"com.spotify.music", 0.44}, {"com.amazon.avod.thirdpartyclient", 0.28}, {"com.globo.globotv", 0.25},
	{"com.disney.disneyplus", 0.18}, {"com.wbd.stream", 0.13}, {"tv.pluto.android", 0.09}, {"com.amazon.mp3", 0.08}, {"deezer.android.app", 0.06},
	{"suamusica.suamusicaapp", 0.06}, {"com.shazam.android", 0.09}, {"com.newleaf.app.android.victor", 0.09}, {"com.storymatrix.drama", 0.08},
	{"com.dramawave.app", 0.06}, {"com.worldance.drama", 0.06}, {"eu.livesport.FlashScore_com", 0.07}, {"com.sofascore.results", 0.09},
	{"de.motain.iliga", 0.07}, {"com.openai.chatgpt", 0.46}, {"com.google.android.apps.bard", 0.26}, {"com.larus.wolf", 0.2},
	{"com.anthropic.claude", 0.05}, {"ai.x.grok", 0.04}, {"com.lemon.lvoverseas", 0.3}, {"com.canva.editor", 0.2}, {"com.camerasideas.instashot", 0.1},
	{"com.picsart.studio", 0.09}, {"com.instagram.basel", 0.07}, {"com.adobe.reader", 0.22}, {"com.microsoft.office.outlook", 0.12},
	{"com.microsoft.office.word", 0.1}, {"com.microsoft.office.excel", 0.09}, {"com.microsoft.teams", 0.09}, {"us.zoom.videomeetings", 0.09},
	{"com.intsig.camscanner", 0.07}, {"com.google.android.apps.docs.editors.docs", 0.14}, {"com.google.android.apps.docs.editors.sheets", 0.13},
	{"com.google.android.apps.authenticator2", 0.09}, {"com.google.android.apps.translate", 0.2}, {"com.google.android.apps.classroom", 0.07},
	{"com.duolingo", 0.15}, {"com.hotmart.sparkle", 0.04}, {"com.google.earth", 0.06}, {"org.mozilla.firefox", 0.05}, {"com.opera.browser", 0.04},
	{"com.brave.browser", 0.04}, {"com.strava", 0.09}, {"com.gympass", 0.11}, {"com.totalpassmobile", 0.07}, {"com.eokoe.smartfitcoach", 0.07},
	{"com.indeed.android.jobsearch", 0.08}, {"com.infojobs.phone", 0.05}, {"br.com.catho.app.vagas.empregos", 0.05}, {"com.app99.driver", 0.04},
	{"com.ubercab.driver", 0.05}, {"com.amazon.kindle", 0.07}, {"wp.wattpad", 0.05}, {"br.com.gold360.skeelo", 0.05}, {"com.amazon.dee.app", 0.08},
	{"com.tuya.smart", 0.06}, {"com.google.android.apps.chromecast.app", 0.08}, {"com.roblox.client", 0.18}, {"com.dts.freefireth", 0.17},
	{"com.block.juggle", 0.16}, {"com.king.candycrushsaga", 0.09}, {"com.ea.gp.fifamobile", 0.07}, {"jp.konami.pesam", 0.07},
	{"com.mojang.minecraftpe", 0.05}, {"com.supercell.brawlstars", 0.06}, {"com.supercell.clashroyale", 0.06}, {"com.miniclip.eightballpool", 0.06},
	{"com.kiloo.subwaysurf", 0.09}, {"com.dreamgames.royalmatch", 0.07}, {"com.firsttouchgames.dls7", 0.05}, {"com.tocaboca.tocalifeworld", 0.04},
	{"com.mobile.legends", 0.03}, {"com.nianticlabs.pokemongo", 0.04},
}

const day = 24.0 // hours

func hours(h float64) time.Duration {
	return time.Duration(h * float64(time.Hour)).Truncate(time.Second)
}

// phoneLife is what the applications of a phone have in common.
type phoneLife struct {
	moment
	zone   *time.Location
	bought time.Time // some time after its system is made, and before now
}

func (e *Emulator) life(m moment) phoneLife {
	built, _ := strconv.ParseInt(e.baseProps["ro.build.date.utc"], 10, 64)
	bought := time.Unix(built, 0).Add(hours(day * (5 + 85*m.draw("bought", 0))))
	if built == 0 || bought.After(m.at) {
		bought = time.Date(m.at.Year()-1, 1, 1, 9, 0, 0, 0, m.at.Location()).Add(hours(day * 300 * m.draw("bought", 1)))
	}
	return phoneLife{m, e.timeZone(), bought}
}

func (l phoneLife) of(what, name string) float64 { return l.draw(what+"\x00"+name, 0) }

// awake is a time of the same day when its owner is up.
func (l phoneLife) awake(at time.Time, what string) time.Time {
	at = at.In(l.zone)
	return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, l.zone).Add(hours(8.5 + 14*l.of("hour", what)))
}

// updated is when an application was brought up to date last: each has its own pace.
func (l phoneLife) updated(name string, since time.Time) time.Time {
	every := hours(day * (5 + 23*l.of("pace", name)))
	first := since.Add(hours(day * 5 * l.of("first update", name)))
	if !l.at.Before(first) {
		return first.Add(l.at.Sub(first) / every * every)
	}
	return since
}

// chosen is an application that is there for certain.
func (l phoneLife) chosen(name string) dvm.Package {
	since := l.awake(l.bought.Add(hours(day*20*l.of("since", name))), name)
	if since.After(l.at) {
		since = l.bought
	}
	return dvm.Package{Name: name, Installed: since, Updated: l.updated(name, since)}
}

// self is the application that runs, as it was when the emulator was made.
func (e *Emulator) self() dvm.Package {
	name := e.vm.App().PackageName
	if name == "" || e.cfg.Unit == "" {
		return dvm.Package{}
	}
	return e.life(moment{e.opened, e.seed()}).chosen(name)
}

// installSelf gives the application the user and the directory of this phone. The user is
// the same while it is there; the directory is another after each update.
func (e *Emulator) installSelf() {
	e.opened = e.kctx.Now()
	self := e.self()
	e.kctx.UID = 10100 + uint32(moment{seed: e.seed()}.draw("user\x00"+self.Name, self.Installed.Unix())*420)
	e.fs.UID = e.kctx.UID
	e.vm.SetInstall(e.cfg.Unit + "\x00" + e.deviceName() + "\x00" + strconv.FormatInt(self.Updated.Unix(), 10) + "\x00")
}

var opens atomic.Uint64

// newPid is the process of an application that was just opened: with the same Config.Epoch
// it is the same.
func (c Config) newPid() int {
	if c.Unit == "" {
		return defaultPid
	}
	at := time.Now().UnixNano() + int64(opens.Add(1)) // two that are opened at once are two
	if c.Epoch != 0 {
		at = c.Epoch * 1000
	}
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s\x00pid\x00%d", c.Unit, at)
	return 3000 + int(moment{seed: h.Sum64()}.draw("pid", 0)*29000) // the kernel's most is 32768
}

// installed is what is in the phone at the moment, by name.
func (e *Emulator) installed(m moment) []dvm.Package {
	of := func(what, name string) float64 { return m.draw(what+"\x00"+name, 0) } // always the same
	life := e.life(m)
	bought, awake, updated := life.bought, life.awake, life.updated

	var out []dvm.Package
	factory := time.Date(2008, 12, 31, 21, 0, 0, 0, time.FixedZone("", -3*3600)) // as Android says of its own
	maker, _ := e.GetProperty("ro.product.manufacturer")
	for _, name := range slices.Concat(everyPhone, makersApps[strings.ToLower(maker)]) {
		p := dvm.Package{Name: name, System: true, Installed: factory, Updated: factory}
		if strings.HasPrefix(name, "com.google.") || name == "com.android.chrome" || name == "com.android.vending" {
			if p.Updated = updated(name, bought); p.Updated.Before(factory) { // the clock is before any Android
				p.Updated = factory
			}
		}
		out = append(out, p)
	}

	taste := 0.7 + 0.6*m.draw("taste for apps", 0) // some have many: what all have, they have too
	for _, a := range popular {
		x, part := of("has", a.name), math.Pow(a.part, 1/taste)
		var since time.Time
		switch {
		case a.part > 0.9 && x < part, x < part*0.85: // it has been there from the first days on
			since = awake(bought.Add(hours(day*40*of("since", a.name)*of("since too", a.name))), a.name)
		case a.part <= 0.9 && x < part*0.85+part*0.4: // it comes and goes, and may come back, some months apart
			every := day * (210 + 390*of("every", a.name))
			from := bought.Add(hours(every * of("phase", a.name)))
			if m.at.Before(from) {
				continue
			}
			n := int64(m.at.Sub(from).Hours() / every)
			start := awake(from.Add(hours(every*(float64(n)+0.4*m.draw("comes\x00"+a.name, n)))), a.name+strconv.FormatInt(n, 10))
			stays := hours(every * (0.12 + 0.45*m.draw("stays\x00"+a.name, n)))
			if m.at.Before(start) || !m.at.Before(awake(start.Add(stays), a.name+" goes"+strconv.FormatInt(n, 10))) {
				continue
			}
			since = start
		default:
			continue
		}
		if m.at.Before(since) {
			continue
		}
		out = append(out, dvm.Package{Name: a.name, Installed: since, Updated: updated(a.name, since)})
	}
	// Those that the test says are there.
	for _, name := range e.cfg.Packages {
		if !slices.ContainsFunc(out, func(p dvm.Package) bool { return p.Name == name }) {
			out = append(out, life.chosen(name))
		}
	}
	for i := range out {
		out[i].Opens = !out[i].System || !hasNoIcon[out[i].Name]
	}
	slices.SortFunc(out, func(a, b dvm.Package) int { return cmp.Compare(a.Name, b.Name) })
	return out
}
