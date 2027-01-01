# Um aparelho por conta

Como fazer cada conta dos seus testes ter sempre o mesmo aparelho, com a vida própria dele: a
bateria que carrega em horas diferentes a cada dia, a temperatura, o disco ocupado e o tempo
desde que foi ligado.

A lista completa dos identificadores, um a um, está em [IDENTIFICADORES.md](IDENTIFICADORES.md).

## Em resumo

1. **Ao criar a conta, sorteie o aparelho uma vez** com `DeviceFor`, a partir do ID da conta.
2. **Salve o nome dele** (`Device.Name`) junto da conta.
3. **Daí em diante, use sempre o nome salvo**, com `KnownDevice`.
4. **Passe o ID da conta em `Config.Unit`**, sempre igual.

O que se salva é só o nome. A rotina do aparelho não precisa ser guardada.

## O código

No seu projeto, `go get github.com/suelsilva/gonidbg@latest` baixa a versão mais nova deste fork.

```go
package contas

import "github.com/suelsilva/gonidbg/emulator"

// Conta é o que o seu sistema guarda de cada uma.
type Conta struct {
	ID       string // um UUID, por exemplo: nunca muda
	Aparelho string // o Device.Name sorteado: nunca muda
}

// Nova sorteia o aparelho da conta. É chamada uma vez só; salve o que ela devolve.
func Nova(id string) (Conta, error) {
	d, err := emulator.DeviceFor(id, emulator.KnownDevicesOf("BR"))
	if err != nil {
		return Conta{}, err
	}
	return Conta{ID: id, Aparelho: d.Name}, nil
}

// Abrir liga o aparelho da conta.
func Abrir(c Conta, so string) (*emulator.Emulator, error) {
	d, err := emulator.KnownDevice(c.Aparelho)
	if err != nil {
		return nil, err // não sorteie outro: a conta trocaria de aparelho
	}
	return emulator.New(emulator.Config{SOPath: so, Device: d, Unit: c.ID})
}
```

A versão do Android vem com o aparelho: não é preciso dizer `Config.API`.

Num banco de dados, basta uma coluna. Se a mesma conta puder ser criada por dois processos ao
mesmo tempo, grave só se ainda não existir e use o que ficou gravado:

```sql
ALTER TABLE contas ADD COLUMN aparelho text;

UPDATE contas SET aparelho = $2 WHERE id = $1 AND aparelho IS NULL;
SELECT aparelho FROM contas WHERE id = $1;
```

O mesmo serve para contas que já existem e ainda não têm aparelho.

## Quem responde: o seu tratador ou a lib

Uma biblioteca nativa pergunta coisas ao Java por JNI: "qual é o Android ID?", "qual é a operadora?". No
emulador não há Java, então alguém tem de responder. A ordem é sempre esta:

1. **O seu tratador**, se você deu um em `Config.JNI`.
2. **A lib**, com o que ela sabe da conta e do aparelho, se o tratador não respondeu.
3. **Ninguém**: a biblioteca recebe `null`, `0` ou `false`, e a chamada aparece em `e.JNIUnanswered()`.

Ou seja: **o tratador é opcional**. Sem ele, tudo o que este documento descreve já responde. Ele serve para o
que só o seu aplicativo sabe, como as classes dele, e para trocar uma resposta da lib por outra num teste.

```go
// Tratador responde ao que é seu; o resto fica para a lib.
type Tratador struct {
	dvm.AbstractJni // o que não estiver escrito aqui fica sem resposta, e a lib responde
	Token           string
}

func (t Tratador) CallStaticObjectMethodV(vm *dvm.VM, class *dvm.Class, sig string, args *dvm.VaList) *dvm.Object {
	switch sig {
	case "com/exemplo/Sessao->token()Ljava/lang/String;": // do aplicativo: a lib não tem como saber
		return vm.Deref(dvm.NewString(vm, t.Token))
	}
	return t.AbstractJni.CallStaticObjectMethodV(vm, class, sig, args) // não é comigo
}

func (t Tratador) CallObjectMethodV(vm *dvm.VM, on *dvm.Object, sig string, args *dvm.VaList) *dvm.Object {
	switch sig {
	case "android/telephony/TelephonyManager->getSimOperatorName()Ljava/lang/String;": // no lugar da lib
		return vm.Deref(dvm.NewString(vm, "Operadora do teste"))
	}
	return t.AbstractJni.CallObjectMethodV(vm, on, sig, args)
}
```

Liga-se assim. Sem a linha `JNI`, quem responde é só a lib:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID,
	JNI: Tratador{Token: "abc123"},
})
```

E chama-se uma função da biblioteca, com o `Context` que ela pede:

```go
h, err := e.CallNativeStatic("com/exemplo/Lib", "info", "(Landroid/content/Context;)Ljava/lang/String;",
	emulator.ArgObject(e.VM().Application()))
if err != nil {
	return err
}
fmt.Println(e.NativeObject(h).Value)
fmt.Println("sem resposta:", e.JNIUnanswered())
```

A mesma biblioteca, com a mesma conta, dos dois jeitos:

| O que ela pergunta | Sem tratador | Com o tratador acima |
|---|---|---|
| Android ID | `e6134dfa60b87e57`, da lib | `e6134dfa60b87e57`, da lib |
| Operadora | `TIM`, da lib | `Operadora do teste`, **do tratador** |
| Bateria | 46%, da lib | 46%, da lib |
| `Sessao.token()`, do aplicativo | **sem resposta** | `abc123`, **do tratador** |

Alguns detalhes:

- **Há um método por tipo de retorno:** `CallObjectMethodV` para textos e objetos, `CallIntMethodV`,
  `CallBooleanMethodV` e assim por diante, e os mesmos com `Static`. Os campos têm `GetObjectField`,
  `GetStaticIntField` e parecidos. Escreva só os que usar.
- **Devolver `nil`, `0` ou `false` passa a vez para a lib.** Se essa for mesmo a sua resposta, chame
  `vm.Answered()` antes de devolver.
- **O tratador é só para o Java (JNI).** O que o código nativo pergunta direto ao sistema se troca em outros
  lugares: propriedades em `Config.Properties`, arquivos em `e.AddFile` ou `Config.FileResolver`.
- **Para descobrir o que falta,** rode a biblioteca sem tratador e veja `e.JNIUnanswered()`, ou use o
  [sotrace](cmd/sotrace/README.md), que lista tudo o que ela pede.

## Por que salvar o nome

`DeviceFor` dá sempre o mesmo aparelho para o mesmo ID **e a mesma lista**. A ordem da lista não
importa, mas o que há nela, sim, e o catálogo cresce de uma versão para outra. Medido com 20.000
contas, ao passar de 96 para 106 aparelhos:

| | Só com o ID | Com o nome salvo |
|---|---|---|
| Continuam com o mesmo aparelho | 91% | 100% |
| Passam para um dos novos | 9% | 0% |
| Passam para outro dos antigos | 0% | 0% |
| Contas novas podem receber os modelos novos | sim | sim |

Quem não quiser salvar nada pode dar a `DeviceFor` uma lista fixa de nomes, escrita no próprio
código, em vez de `KnownDevicesOf("BR")`. Nenhuma conta muda, mas os modelos novos só entram
quando a lista for mexida, e aí volta a valer a primeira coluna.

## O que muda e o que não muda

| Sempre igual na conta | Varia com a data e a hora |
|---|---|
| Modelo, versão do Android, processador, memória, tela | Carga da bateria, e se está carregando |
| Placa de vídeo, sensores, câmeras, formatos | Temperatura |
| Quanto do disco está ocupado | Velocidade dos núcleos e memória livre |
| Os hábitos do dono: se carrega depressa, se usa muito | Há quanto tempo está ligado |
| Operadora, identificadores de teste, ajustes | Rede (Wi-Fi ou móvel) e `boot_id` |
| Os aplicativos que o dono sempre usa | Os que ele instala e remove, de meses em meses |

Nenhum dia é igual a outro. Estes são dois Moto G84 na mesma semana de janeiro de 2027, com as
recargas de cada dia:

| Dia | `Unit: "celular-1"` | `Unit: "celular-2"` |
|---|---|---|
| Segunda, 4 | 16:29 às 17:41, no computador; 22:55 até de manhã | 21:07 até de manhã |
| Terça, 5 | 22:22 até de manhã | 17:32 às 17:55 |
| Quarta, 6 | 12:59 às 15:55, no computador | 08:54 às 10:18; 20:24 às 21:16, no computador; 22:13 às 23:05 |

Rodar o `celular-1` de novo, noutro dia ou noutro computador, dá esta mesma tabela: a conta sai
do modelo, do `Unit` e da hora, e nada é guardado. Pode-se também perguntar por qualquer momento,
em qualquer ordem.

## Para não perder a consistência

- **O ID tem de ser idêntico, letra por letra.** `ABC` e `abc` são contas diferentes.
- **Não troque o ID nem o aparelho.** O modelo também entra na conta: com outro, a rotina é outra.
- **Deixe `RandSeed` em zero.** Ele fixa os números aleatórios do sistema, que num aparelho real
  nunca se repetem, e também muda a rotina.
- **Deixe `Epoch` em zero** para usar a hora de agora. Com um valor, o relógio para naquele
  instante, o que serve para repetir um teste.
- **O fuso horário é o de São Paulo** em todos os aparelhos do catálogo. Quem o mudar em
  `Config.Properties` (`persist.sys.timezone`) deve usar o mesmo sempre naquela conta.
- **Se `KnownDevice` der erro, pare.** Sortear outro no lugar trocaria o aparelho da conta sem
  ninguém perceber.
- **Uma versão nova do gonidbg pode corrigir dados de um modelo.** O aparelho da conta continua o
  mesmo, mas um valor que estava errado passa a sair certo.

## O ID da conta

`Config.Unit` é um texto (`string`): serve um UUID, um número, um e-mail, qualquer coisa que
identifique a conta. Um número só precisa virar texto antes:

```go
unit := strconv.FormatInt(conta.ID, 10) // 42 vira "42"
```

`"42"`, `"042"` e `" 42"` são contas diferentes. Escolha uma forma e use sempre a mesma, em
`DeviceFor` e em `Config.Unit`.

## O aplicativo e o processo

A biblioteca pode perguntar em que aplicativo está rodando. Você diz qual é ao criar o emulador, de um de dois
jeitos. **Com o APK**, que é o melhor, porque a lib lê tudo dele:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID,
	DexPath: "seuapp.apk",
})
```

**Sem o APK**, só com o nome do pacote:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID,
	ProcessName: "com.suaempresa.app",
})
```

| O que a biblioteca vê | Com o APK | Só com o nome | Sem nenhum |
|---|---|---|---|
| `getPackageName` | o do APK | o que você deu | sem resposta |
| `/proc/self/cmdline` e o nome em `status` | o do APK | o que você deu | `com.gonidbg.app` |
| Pasta do APK e da biblioteca | `/data/app/~~…/<pacote>-…` | idem | sem o nome do pacote |
| Versão, assinatura, permissões, `<queries>` | as do APK | sem resposta | sem resposta |

**Não deixe os dois de fora:** `com.gonidbg.app` mostra que é um emulador. Com os dois, o APK diz o pacote, e
`ProcessName`, o nome do processo, para testar um secundário como `com.suaempresa.app:push`.

O resto sai da conta. O Java, as chamadas de sistema e o `/proc` dizem o mesmo:

| O quê | Por onde se pergunta | Quando muda |
|---|---|---|
| PID | `getpid`, `Process.myPid`, `/proc/self/status` | a cada `emulator.New`, como ao abrir o aplicativo de novo |
| Processo pai (o zigoto) | `getppid`, `PPid` | quando o aparelho reinicia |
| Usuário do aplicativo | `getuid`, `Process.myUid`, `ApplicationInfo.uid`, os grupos e o SELinux | nunca |
| Pasta de instalação | `getPackageCodePath`, `sourceDir`, `/proc/self/maps` | quando o aplicativo é atualizado, a cada 5 a 28 dias |
| Data de instalação | `PackageInfo.firstInstallTime` | nunca |
| Data de atualização | `PackageInfo.lastUpdateTime` | quando o aplicativo é atualizado |
| Quem instalou | `getInstallSourceInfo`, `getInstallerPackageName`: a Play Store | nunca |

A conta do Moto G84, com o pacote `com.exemplo.app`:

| Momento | PID | Pai | Usuário | Atualizado em |
|---|---|---|---|---|
| 04/01, 15:00 | 8932 | 1374 | 10489 | 29/12/2026 |
| 04/01, 15:01 | 30866 | 1374 | 10489 | 29/12/2026 |
| 12/01, 15:00 | 24794 | 941 | 10489 | 29/12/2026 |
| 20/02, 15:00 | 30269 | 1476 | 10489 | 11/02/2027 |

A cópia dela foi instalada em 24/12/2024. Para um PID escolhido por você, use `Config.Pid`. Com `Epoch`, o PID é sempre o
mesmo para aquele instante, o que serve para repetir um teste. Sem `Unit`, valem os de sempre: PID 28859, pai 612 e
usuário 10000.

### O nome do aplicativo

`loadLabel` lê o nome do APK, no idioma da conta. Sem APK, diga qual é:

```go
e.VM().App().Label = "Meu Aplicativo"
```

`InstallSourceInfo.getOriginatingPackageName` é sempre nulo: o Android só diz quem baixou o aplicativo a quem tem
`INSTALL_PACKAGES`, que nenhum aplicativo comum tem.

### A pilha de chamadas

`Throwable.getStackTrace` traz os métodos nativos em execução, como `com.exemplo.Lib.sign(Native Method)`. Num celular há
mais abaixo: o código Java que chamou o método, até o começo do aplicativo. Ele não roda aqui, e a lib não o inventa. Se
a sua `.so` o lê, responda no tratador com a lista inteira:

```go
elemento := vm.ResolveClass("java/lang/StackTraceElement")
return &dvm.Object{Class: vm.ResolveClass("[Ljava/lang/StackTraceElement;"), Value: []*dvm.Object{
	{Class: elemento, Value: dvm.NativeFrame("com/exemplo/Lib", "sign")},
	{Class: elemento, Value: dvm.StackFrame{Class: "com.exemplo.Login", Method: "entrar", File: "Login.java", Line: 42}},
}}
```

A lista vazia só acontece numa thread criada pela própria `.so`, e assim é aqui também.

## Muitas contas: abrir na hora, snapshot ou pool

Abrir um emulador com conta leva de 10 a 20 ms, então **não é preciso deixar um aberto para cada conta**. Há três jeitos:

| | O que é | Quando usar |
|---|---|---|
| **Abrir na hora** | `emulator.New`, chamar, `Close` | muitas contas, poucas chamadas de cada uma |
| **Snapshot** | uma foto do emulador pronto: `e.Snapshot()` e `e.Restore(s)` voltam a ele em microssegundos | repetir chamadas na mesma conta, cada uma partindo do mesmo ponto |
| **Pool** | vários emuladores prontos da **mesma** conta, que voltam ao começo sozinhos entre um uso e outro | muitas chamadas ao mesmo tempo para a mesma conta |

Medido num processador de dois núcleos (i3-7020U), com uma biblioteca pequena:

| | Resultado |
|---|---|
| 1.000 contas diferentes, abertas na hora, 4 por vez | 8 s, com pico de 102 MB de memória |
| Deixar uma conta aberta | cerca de 3 MB cada |
| Pool de 4, na mesma conta | pronto em 20 a 40 ms; 10.900 chamadas por segundo |

### Uma conta não vê nada de outra

Cada emulador tem a própria memória, os próprios arquivos, propriedades, objetos do Java e processo, também quando várias contas
rodam em paralelo. A única coisa em comum é o conteúdo **original** dos arquivos das bibliotecas, as do Android e a sua, lido uma
vez do disco (e a lista de nomes e tamanhos dos arquivos do sistema de cada modelo, que ninguém altera):

- O sistema operacional o deixa somente para leitura. Um erro que tentasse escrever ali encerraria o programa, em vez de passar
  algo para outra conta.
- Quem muda uma parte de uma biblioteca, mesmo do código dela, muda uma cópia só sua.
- Fora do Linux, Android, macOS e iOS essa trava não é usada, e cada emulador tem uma cópia de tudo.

`TestUnitsAreApart` confere isso: seis contas abertas ao mesmo tempo escrevem um segredo em toda a memória, em arquivos e em
propriedades, e nenhuma acha o de outra, nem as que são abertas depois.

Duas coisas dependem do seu programa: um tratador que guarda dados fora do emulador, e um pool, que é de **uma** conta só. Para
outra conta, abra outro emulador ou outro pool.

Para muitas contas, limite quantas abrem ao mesmo tempo. O número de núcleos é um bom começo:

```go
vagas := make(chan struct{}, runtime.NumCPU()) // uma para o programa inteiro

func chamar(c Conta, so string, fazer func(*emulator.Emulator) error) error {
	vagas <- struct{}{}
	defer func() { <-vagas }()
	e, err := Abrir(c, so)
	if err != nil {
		return err
	}
	defer e.Close()
	return fazer(e)
}
```

Para uma conta só, com muitas chamadas:

```go
p, err := emulator.NewPool(4, emulator.Config{SOPath: so, Device: d, Unit: conta.ID}, func(e *emulator.Emulator) error {
	// roda uma vez em cada um, antes da foto: inicialize aqui a biblioteca
	return nil
})
if err != nil {
	return err
}
defer p.Close()

err = p.Do(ctx, func(e *emulator.Emulator) error {
	// uma chamada; o que ela mudar é desfeito antes da próxima
	return nil
})
```

Três cuidados:

- **Um pool é de uma conta.** O ID faz parte do `Config`; para outra conta, outro pool.
- **O que a biblioteca grava some** quando o emulador fecha ou volta à foto. `e.AddFile` põe um
  arquivo antes da chamada; para tirar os que ela gravou ainda não há função pronta ([PENDENCIAS.md](PENDENCIAS.md)).
- **A rede, o PID e o `boot_id` são os de quando o emulador abriu.** A bateria e a hora seguem andando. Num pool que fica
  aberto por dias, recrie-o de vez em quando, para o aparelho reiniciar e mudar de rede como os outros.

## Os dados do dono

Com `Config.Unit`, o aparelho também tem um dono: operadora, rede, ajustes e identificadores, todos
saídos do ID da conta e coerentes entre si. O Java, as propriedades do sistema e o código nativo
dizem a mesma coisa. Sem `Unit`, nada disto existe e a pergunta vai para o seu tratador de JNI. Ele,
aliás, é sempre ouvido primeiro: o que você já responde continua valendo.

`Emulator.Owner` dá os mesmos valores em Go, para conferir no teste o que a biblioteca recebeu:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID})
if err != nil {
	return err
}
defer e.Close()

o := e.Owner()
fmt.Println(o.AndroidID, o.AdvertisingID, o.Email)
fmt.Println(o.IMEI, o.IMSI, o.ICCID, o.Serial)
fmt.Println(o.Carrier.Name, o.Carrier.Code, o.Wifi, o.Interface, o.Address)
fmt.Println(o.Started.Format("02/01 15:04"), o.BootID)
```

Duas contas, em 4 de janeiro de 2027 às 15h:

| | Conta `0b9d1c52-…-000000000001`, Moto G84 | Conta `42`, Galaxy S24 |
|---|---|---|
| Android ID | `e6134dfa60b87e57` | `afc02f32513c7e57` |
| Publicidade | `60195c3e-1b1a-4724-9d55-510e7e577e57` | `99647057-6197-4b6d-996d-144b7e577e57` |
| App Set ID | `85247e29-74e0-465a-bb83-ffb57e577e57` | `ccdfce78-f073-49d3-a26a-2e557e577e57` |
| Serviços do Google (GSF), em hexadecimal | `319b6c21ddd47e57` | `3af4ee61d37a7e57` |
| DRM (Widevine) | `5c58cbc9…7e577e57` (32 bytes) | `e2c26f69…7e577e57` (32 bytes) |
| E-mail | `test-24a60e4a5c@example.com` | `test-66e9ee302e@example.com` |
| IMEI | `007357006861832`, `007357001691416` | `007357003370100` |
| IMSI | `001010908702627` | `001013196242045` |
| Chip (ICCID) | `8900101406220601025` | `8900101044968930676` |
| Número de série | `3BD403F27E57` | `46E105847E57` |
| Operadora | TIM, 72403 | VIVO, 72411 |
| Rede | Wi-Fi, `wlan0`, 192.168.15.88 | móvel, `rmnet1`, 10.117.236.188 |

### Por onde a biblioteca pergunta

| Grupo | Chamadas respondidas |
|---|---|
| Android ID | `Settings.Secure.getString(…, "android_id")` |
| Publicidade | `AdvertisingIdClient.getAdvertisingIdInfo`, `getId`, `isLimitAdTrackingEnabled` |
| DRM | `MediaDrm` e `AMediaDrm` do Widevine: `deviceUniqueId`, `securityLevel`, `maxHdcpLevel` e outras |
| Outros do Google | `AppSet.getClient`, `getAppSetIdInfo` e `Tasks.await`; o GSF ID por `ContentResolver.query` em `content://com.google.android.gsf.gservices` |
| Telefone | `getImei`, `getDeviceId`, `getSubscriberId`, `getSimSerialNumber`, `Build.getSerial` |
| Operadora | `getSimOperator`, `getNetworkOperator`, os nomes, o país, `getSimState`, `getPhoneCount`; e `gsm.*` |
| Rede | `ConnectivityManager`, `NetworkCapabilities`, `NetworkInfo`, `LinkProperties`, `WifiManager`, `WifiInfo` (sinal, velocidade, frequência), `DhcpInfo`, `NetworkInterface`, `InetAddress`, `Proxy`; e `getifaddrs`, `ioctl` |
| Permissões | `checkSelfPermission`, `ContextCompat.checkSelfPermission`, `PackageManager.checkPermission` |
| Tela | `Display`: `getMetrics`, `getRealMetrics`, `getSize`, `getRealSize`, `getRefreshRate`, `getRotation` |
| Hora | `TimeZone`, `Calendar`, `DateFormat.is24HourFormat` |
| Disco | `StatFs`, `Environment.getExternalStorageState` |
| Som e aparência | `AudioManager` (volume, modo silencioso), `UiModeManager.getNightMode`, `InputMethodManager` |
| Navegador | `WebSettings.getDefaultUserAgent` |
| Quem observa | `isUserAMonkey`, `Debug.waitingForDebugger`, `Runtime.exec` de `su` e parecidos (não existem), `availableProcessors` |
| Aplicativos | `getInstalledPackages`, `getInstalledApplications`, `queryIntentActivities` (os que têm ícone), `getLaunchIntentForPackage`, `getRunningAppProcesses`, `getPackageInfo`, `getApplicationInfo`, `getInstallerPackageName`, `getInstallSourceInfo` |
| O próprio aplicativo | `ApplicationInfo.loadLabel`, `getApplicationLabel` (o nome, lido do APK), `Throwable.getStackTrace` ([até o método nativo](#a-pilha-de-chamadas)) |
| Ajustes | `Settings.Secure`, `Global` e `System`: `getInt`, `getLong`, `getFloat`, `getString` |
| Pessoais | `getLastKnownLocation` recusada; `BluetoothAdapter.getName` recusado do Android 12 em diante; `AccountManager.getAccounts` vazia |
| Reinício | `/proc/sys/kernel/random/boot_id` |

O e-mail não chega a nenhum aplicativo: está em `Owner` para o seu próprio teste.

### Arquivos do sistema e do fabricante

Cada aparelho do catálogo tem, com o nome e o tamanho reais, tudo o que o sistema oficial dele traz em `framework`, `lib` e `lib64`
de `/system`, `/system_ext` e `/product`, e os programas `app_process`, `app_process32`, `app_process64`, `sh` e `toybox`. Vale para
`access`, `faccessat`, `stat`, `readlink` e a listagem das pastas: o que o celular tem existe, e o que ele não tem dá
"não existe". São listas dos mesmos sistemas de onde vieram as propriedades, então o fabricante dos arquivos e o de
`ro.product.manufacturer` combinam sempre.

Procurar o fabricante por um arquivo só funciona com o arquivo certo. Nos 171 sistemas do catálogo:

| Fabricante | Arquivo | Em quantos |
|---|---|---|
| Samsung | `/system/framework/com.samsung.device.jar` | 45 de 45 |
| Motorola | `/system/framework/com.motorola.motosignature.jar` | 44 de 44 |
| Motorola | `/system/framework/com.motorola.frameworks.core.addon.jar` | 40 de 44: falta no G04, G06, G15 e G17 |
| Xiaomi | `/system_ext/framework/miui-framework.jar` | 58 de 61: falta nos que vêm sem MIUI (Redmi A3x, Redmi A5, POCO C71) |
| Google | `/system_ext/framework/google-ril.jar` | 21 de 21 |

Nenhum deles existe num aparelho de outro fabricante. Três enganos comuns, que reprovariam celulares de verdade:

- **`/system/lib`** tem as bibliotecas de 32 bits e não existe em muitos aparelhos novos. Procure também em `/system/lib64`.
- **`app_process32`** só existe em 112 dos 171. `app_process64` existe em todos.
- **O `miui-framework.jar`** não está em `/system/framework` em nenhum Xiaomi com Android 14 ou mais novo.

O conteúdo desses arquivos não vem junto: abrir um deles dá "permissão negada". Se a sua `.so` lê algum, entregue-o com `e.AddFile`
ou `Config.FileResolver`, que valem mais que a lista. O resto de `/system` e a partição `/vendor` ficam como antes: só há o
que a lib usa.

### Permissões

`checkSelfPermission` segue o manifesto do APK. As que o Android dá sozinho, como `INTERNET`, valem se o
manifesto as pede. As que dependem do usuário, como câmera e localização, começam **negadas**. Para dizer que
ele aceitou:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID,
	Granted: []string{"android.permission.CAMERA", "android.permission.READ_PHONE_STATE"}})
```

Com uma permissão dada, o que depende dela e a lib não sabe, como a localização, vai para o seu tratador, em
vez de ser recusado. Sem APK, a lib não sabe o que o manifesto pede: diga em `e.VM().App().Permissions`.

### IMEI, IMSI, chip e número de série

Do Android 10 em diante, um aplicativo comum que os pede recebe `SecurityException`, e é o que acontece
aqui. Se o seu for um aplicativo do sistema, ou se você quiser testar o caminho em que eles chegam,
diga que ele tem a permissão:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID, PhoneState: true})
```

Vale testar os dois: com a recusa é que a biblioteca vai rodar na maioria dos aparelhos. No Android 6, o
número de série está em `Build.SERIAL` e em `ro.serialno`, sem permissão, como era.

### Aplicativos instalados

Cada conta tem os seus. O catálogo tem 170 aplicativos populares no Brasil, e cada dono fica com uma
parte, de uns 10 a uns 50, além dos que vêm de fábrica com o Android e com a marca do aparelho. A maioria
fica para sempre; outros são instalados, removidos e, às vezes, instalados de novo, **com meses entre uma
coisa e outra**. Tudo sai da conta e da data, sem guardar nada, como a bateria e o `boot_id`.

A conta do Moto G84 é a mesma de antes. Em 4 de janeiro ela tem 19:

```text
br.gov.caixa.fgts.trabalhador
br.gov.dataprev.carteiradigital
br.gov.datasus.cnsdigital
br.jus.tse.eleitoral.etitulo
com.canva.editor
com.google.android.apps.walletnfcrel
com.gympass
com.instagram.android
com.itau
com.mercadopago.wallet
com.netflix.mediaclient
com.nu.production
com.picpay
com.strava
com.taxis99
com.tuya.smart
com.ubercab
com.whatsapp
com.whatsapp.w4b
```

E isto é o que muda nela no resto de 2027:

| Dia | O que faz | Aplicativo |
|---|---|---|
| 08/02 | remove | `com.mercadopago.wallet` |
| 13/02 | remove | `br.jus.tse.eleitoral.etitulo` |
| 21/02 | remove | `com.canva.editor` |
| 22/02 | remove | `br.gov.dataprev.carteiradigital` |
| 06/05 | instala | `com.google.android.apps.bard` |
| 14/06 | instala | `br.com.riachuelo.app` |
| 16/07 | instala | `com.canva.editor` |
| 16/08 | instala | `br.jus.tse.eleitoral.etitulo` |
| 24/08 | instala | `br.gov.dataprev.carteiradigital` |
| 14/09 | remove | `br.com.riachuelo.app` |
| 14/09 | remove | `com.canva.editor` |
| 15/10 | remove | `com.google.android.apps.bard` |
| 29/10 | instala | `br.gov.meugovbr` |
| 10/11 | remove | `br.jus.tse.eleitoral.etitulo` |
| 13/11 | instala | `br.com.intermedium` |
| 27/11 | instala | `com.mercadopago.wallet` |
| 07/12 | instala | `br.com.riachuelo.app` |

O Canva sai em fevereiro, volta em julho e sai de novo em setembro. Em Go, a lista do momento:

```go
for _, p := range e.Owner().Packages {
	if !p.System {
		fmt.Println(p.Name, p.Installed.Format("02/01/2006"), p.Updated.Format("02/01/2006"))
	}
}
```

**`Owner.Packages` é tudo o que há no aparelho; a biblioteca vê só o que o Android a deixa ver.** Isso sai do
manifesto do seu APK:

| O manifesto | O que o aplicativo vê |
|---|---|
| Não pede nada | Ele mesmo, `android`, Play Store, Google Play Services, o de mídia e o WebView |
| `<queries>` com pacotes | Esses também, se a conta os tiver |
| `<queries>` com um `<intent>` de `MAIN` | Todos |
| Permissão `QUERY_ALL_PACKAGES` | Todos |
| `targetSdkVersion` 29 ou menor, ou Android até o 10 | Todos |

Perguntar por um que não há, ou que ele não pode ver, dá `NameNotFoundException` nos dois casos, como no
Android. Dos que vê, sabe o nome, quando foi instalado e atualizado, se é do sistema e que veio da Play Store;
o número da versão fica para o seu tratador.

Os pacotes que todos veem são `android`, `com.android.vending`, `com.google.android.gms`,
`com.google.android.providers.media.module` e `com.google.android.webview`.

Sem APK, diga você o que o manifesto diria:

```go
app := e.VM().App()
app.PackageName, app.TargetSDK = "com.exemplo.app", 34
app.Queries = []string{"com.whatsapp", "com.nu.production"} // ou "*", para todos
```

E, para um teste que precisa de um aplicativo instalado e visível em qualquer conta:

```go
e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta.ID,
	Packages: []string{"com.whatsapp", "com.android.chrome"}})
```

### Ajustes

| Tabela | Nomes |
|---|---|
| `Global` | `adb_enabled`, `development_settings_enabled`, `airplane_mode_on`, `auto_time`, `auto_time_zone`, `device_provisioned`, `mobile_data`, `stay_on_while_plugged_in`, `wifi_on`, `bluetooth_on` |
| `System` | `screen_brightness`, `screen_brightness_mode`, `screen_off_timeout`, `accelerometer_rotation`, `font_scale` |
| `Secure` | `android_id`, `default_input_method`, `accessibility_enabled`, `location_mode` |

Os outros vão para o seu tratador. A depuração vem sempre desligada, e o bloqueio de tela, ativado.

## Ligar, desligar e reiniciar

**Não há nada a chamar.** Criar um emulador não liga o telefone: é como abrir o aplicativo num telefone
que já estava ligado. E fechá-lo (`e.Close`) é fechar o aplicativo, não o telefone.

O telefone reinicia sozinho, conforme a data, mais ou menos uma vez por semana, em dia e hora diferentes
para cada conta. A conta do Moto G84 acima, sempre às 15h:

| Dia | Ligado desde | `boot_id` |
|---|---|---|
| 4 a 9 de janeiro | 28/12, 14:58 | `0539c356-e63b-4803-92a0-6810812dc583` |
| 10 a 14 de janeiro | 10/01, 12:33 | `4855d1bd-5a13-4dda-ad0e-7c499ede02f3` |
| 15 de janeiro | 14/01, 20:53 | `2c3195c8-e374-4398-b2fc-9a6c9ed4dd0d` |

Rodar a biblioteca dez vezes no dia 5 dá dez vezes o mesmo `boot_id`, com o tempo ligado crescendo entre
uma e outra. No uso normal basta não mexer em `Epoch`: vale a hora de agora.

Para testar o que a biblioteca faz depois de um reinício, sem esperar, escolha duas datas:

```go
func ligado(d *emulator.Device, conta, so string, quando time.Time) (string, error) {
	e, err := emulator.New(emulator.Config{SOPath: so, Device: d, Unit: conta, Epoch: quando.Unix()})
	if err != nil {
		return "", err
	}
	defer e.Close()
	// ... chame aqui a função da biblioteca ...
	return e.Owner().BootID, nil
}
```

Duas semanas de diferença bastam para haver um reinício no meio. `Config.Uptime` também muda há quanto
tempo ele está ligado; com ele e sem `Epoch`, cada execução é um reinício novo.

O que a biblioteca grava em arquivos some com o emulador. Se ela compara o `boot_id` com um que guardou
antes, leve os arquivos de uma execução para a outra.

O que ainda falta, e o que fica para depois, está em [PENDENCIAS.md](PENDENCIAS.md). As datas e os números dos
arquivos de cada conta, em [IDENTIFICADORES.md](IDENTIFICADORES.md#os-sinais-indiretos).

## O formato de cada valor

Um teste (`TestFormats`) confere isto nos 171 aparelhos, em horas diferentes, e que os valores combinam entre si:

| Valor | Formato ou unidade |
|---|---|
| Android ID | 16 dígitos hexadecimais, minúsculos |
| Publicidade, App Set ID, `boot_id` | UUID versão 4, minúsculo |
| GSF ID | número decimal de 64 bits, que em hexadecimal começa por 3 |
| DRM | 32 bytes |
| IMEI | 15 dígitos, com o dígito de controle certo |
| IMSI | 15 dígitos |
| Chip (ICCID) | 19 dígitos, começando por 89, com o dígito de controle certo |
| Número de série | 12 letras e números; o formato próprio de cada marca não é imitado |
| Operadora | 5 dígitos: 724, do Brasil, e o código da rede |
| Bateria | carga em %, tensão em mV, corrente em µA (negativa ao gastar), carga em µAh, temperatura em décimos de °C |
| Disco e memória | bytes, com o disco em blocos de 4096 |
| Tela | pixels, densidade em dpi, taxa em Hz |
| Sinal do Wi-Fi | dBm, negativo; velocidade em Mbps, frequência em MHz |
| Endereço no Java (`getIpAddress`) | inteiro, com o primeiro número no byte mais baixo |
| Datas de instalação | milissegundos desde 1970 |

Quando a lib não sabe um valor, ela não inventa nem diz que ele não existe: a pergunta vai para o seu tratador. É o
caso do número de chips em 50 aparelhos (os da Samsung e alguns Pixel) e, no DRM, de tudo além de fabricante, nível
de segurança (143 aparelhos), HDCP, algoritmos e `deviceUniqueId`.

## A marca de teste

Os identificadores têm o formato e o tamanho dos verdadeiros, são únicos por conta e não mudam, e o
dígito de controle do IMEI e do chip confere. Mas todos se reconhecem:

- Android ID, publicidade, App Set ID, GSF ID, DRM e número de série **terminam** em `7e57` ("test", em
  hexadecimal);
- o IMEI começa por `00`, reservado para aparelhos de teste, e o IMSI e o chip são da rede `001 01`, a de
  testes. Por isso o IMSI não começa pelo código da operadora;
- o e-mail é de `example.com`, domínio reservado para exemplos.

A marca fica no fim para não atrapalhar amostras: o começo de cada um se espalha por igual, como nos
verdadeiros, e pode-se separar contas pelo primeiro dígito ou por prefixo. Ao separar pelo **resto de uma
divisão**, pelo fim do ID ou pelo IMEI, IMSI e chip, use antes um resumo (`SHA-256`) do valor inteiro, porque ali
a marca aparece.

É de propósito: servem para exercitar a sua biblioteca, que lê, confere e calcula com eles como faria com
outros, e não para passar por aparelhos de clientes num serviço de terceiros. Quem os vir num registro
sabe que vieram de um teste.

O Android ID depende também de quem assinou o APK, como no Android 8 em diante: aplicativos de donos
diferentes veem valores diferentes na mesma conta.

## O que é estimado e o que não existe

- **Estimados:** a fatia de cada operadora, os horários de Wi-Fi, o nome exato da interface móvel, os
  ajustes, os aplicativos de fábrica e os que todos veem. São plausíveis, e não medidos num aparelho.
- **Quantos têm cada aplicativo:** os 170 nomes foram conferidos um a um na Google Play do Brasil. A proporção
  segue pesquisas só para WhatsApp, Instagram, Facebook, TikTok, Kwai e Threads (Panorama Mobile Time/Opinion
  Box); a dos outros é estimada, a partir dos mais baixados no país (AppMagic, pelo Mobile Time).
- **A rede** é a do momento em que o emulador é criado e não muda enquanto ele roda.
- **O tipo da rede móvel** (4G, 5G) é sempre LTE, e só com a permissão de telefone. Antenas ficam para o seu
  tratador, e o número de telefone vem vazio, como na maioria dos chips.
- **A versão do navegador** embutido é calculada pela data, com uma nova a cada quatro semanas.
- **A taxa de atualização da tela** é a mais alta que donos do modelo registraram; 38 dos 171 aparelhos não têm
  esse registro, e neles a pergunta vai para o seu tratador.
- **A pilha de chamadas** do Java e o que um programa de verdade responderia em `Runtime.exec` ficam para o seu
  tratador.
- **Play Integrity e atestado de chaves** não existem aqui: dependem de segredos que só o chip de cada
  aparelho tem.

## Escolher entre menos aparelhos

A lista é sua: pode ser filtrada antes do sorteio. Só os do Brasil com Android 15, por exemplo:

```go
var nomes []string
for _, nome := range emulator.KnownDevicesOf("BR") {
	d, err := emulator.KnownDevice(nome)
	if err != nil {
		return err
	}
	if d.Properties["ro.build.version.release"] == "15" {
		nomes = append(nomes, nome)
	}
}
d, err := emulator.DeviceFor(contaID, nomes)
```

Isso lê os arquivos dos aparelhos: faça uma vez, ao iniciar o programa, e guarde a lista. Para ver
quais há: `gonidbg -devices BR`.

## Na linha de comando

Use o nome salvo e o ID da conta:

```bash
gonidbg -device moto-g84 -unit 0b9d1c52-6f0e-4a57-9c3e-000000000001 lib.so funcao
sotrace -aparelho moto-g84 -unidade 0b9d1c52-6f0e-4a57-9c3e-000000000001 lib.so
```

Mais em [ANDROID14.md](ANDROID14.md#the-phones) (de onde vêm os dados, em inglês) e em
[PHONES.md](PHONES.md) (o que confirma cada modelo). Os exemplos deste documento rodam nos testes, em
`emulator/example_contas_test.go` e `emulator/example_tratador_test.go`.
