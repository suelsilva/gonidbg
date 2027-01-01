# Os identificadores de uma conta

Todos os IDs que a lib gera sozinha a partir de `Config.Unit` (o ID da conta), com o formato de cada um, por
onde a biblioteca os lê e quando mudam. Como sortear o aparelho e usar a conta está em [CONTAS.md](CONTAS.md).

## Em resumo

- **São 11 identificadores**, mais o endereço IP da rede da conta.
- Saem do ID da conta e do modelo do aparelho. **Nada é guardado:** a mesma conta tem sempre os mesmos.
- Contas diferentes têm IDs diferentes.
- **Todos são de teste, e se reconhecem.** Nenhum pertence a um aparelho de verdade.
- O tratador de JNI (`Config.JNI`) é ouvido antes: se ele responder, vale a resposta dele.

## Os que são gerados

| Identificador | Formato | Parte que varia por conta | Parte fixa |
|---|---|---|---|
| **Android ID** | 16 dígitos hexadecimais | os 12 primeiros | termina em `7e57` |
| **ID de publicidade** | UUID versão 4 | os 24 primeiros dígitos, menos os que o UUID fixa | termina em `7e577e57` |
| **App Set ID** | UUID versão 4 | igual ao de publicidade | termina em `7e577e57` |
| **GSF ID** | número de 64 bits, lido em decimal | 11 dígitos hexadecimais | em hexadecimal, começa por `3` e termina em `7e57` |
| **DRM** (`deviceUniqueId` do Widevine) | 32 bytes | os 28 primeiros | termina em `7e577e57` |
| **IMEI**, um por chip | 15 dígitos, o último de controle | 6 dígitos, e o de controle | começa por `00735700`, de aparelho de teste |
| **IMSI** | 15 dígitos | os 10 últimos | começa por `00101`, a rede de testes |
| **Chip (ICCID)** | 19 dígitos, o último de controle | 11 dígitos, e o de controle | começa por `8900101` |
| **Número de série** | 12 letras e números | os 8 primeiros | termina em `7E57` |
| **E-mail** | `test-…@example.com` | 10 dígitos hexadecimais | domínio reservado para exemplos |
| **`boot_id`** | UUID versão 4 | todo | nada: vale só até o aparelho reiniciar |

O endereço IP é `192.168.x.y` no Wi-Fi e `10.x.y.z` na rede móvel. Também sai da conta, mas é da rede local e se
repete entre contas, como nas casas de verdade.

## A marca de teste de cada um

| Identificador | Tem marca? | De que tipo | Onde | Valor |
|---|---|---|---|---|
| Android ID | sim | própria da lib | no fim | `7e57` |
| ID de publicidade | sim | própria da lib | no fim | `7e577e57` |
| App Set ID | sim | própria da lib | no fim | `7e577e57` |
| GSF ID | sim | própria da lib | no fim, em hexadecimal; em decimal não se vê | `7e57` |
| DRM | sim | própria da lib | no fim | `7e577e57` |
| Número de série | sim | própria da lib | no fim | `7E57` |
| IMEI | sim | **padrão oficial**: `00` é reservado para aparelhos de teste | no começo | `00735700` |
| IMSI | sim | **padrão oficial**: país `001`, rede `01`, a de testes | no começo | `00101` |
| Chip (ICCID) | sim | feita a partir da rede de testes do IMSI | no começo | `8900101` |
| E-mail | sim | **padrão oficial**: `example.com` é reservado para exemplos | começo e domínio | `test-` e `@example.com` |
| `boot_id` | **não** | | | |

Em resumo: **seis têm a marca própria da lib, no fim**; **quatro usam um padrão de teste no começo**, e o e-mail também no
domínio; **um não tem marca nenhuma**.

Também não têm marca os outros valores que saem da conta: operadora, endereço IP, PID, processo pai, usuário do
aplicativo, pasta e datas de instalação, aplicativos, ajustes, bateria e o resto que está em [CONTAS.md](CONTAS.md).

## Duas contas de exemplo

Em 4 de janeiro de 2027, às 15h de Brasília:

| | `0b9d1c52-6f0e-4a57-9c3e-000000000001`, Moto G84 | `42`, Galaxy S24 |
|---|---|---|
| Android ID | `e6134dfa60b87e57` | `afc02f32513c7e57` |
| Publicidade | `60195c3e-1b1a-4724-9d55-510e7e577e57` | `99647057-6197-4b6d-996d-144b7e577e57` |
| App Set ID | `85247e29-74e0-465a-bb83-ffb57e577e57` | `ccdfce78-f073-49d3-a26a-2e557e577e57` |
| GSF ID, em decimal | `3574569621960031831` | `4248282452444479063` |
| DRM | `5c58cbc9d68464c9b17535f8b7891e0d6a8ae1d986a931f7bd2b6d197e577e57` | `e2c26f69d1c36f698b4ea7ffb8f1ebb9b0c405cac09b0dccb9c638877e577e57` |
| IMEI | `007357006861832`, `007357001691416` | `007357003370100` |
| IMSI | `001010908702627` | `001013196242045` |
| Chip | `8900101406220601025` | `8900101044968930676` |
| Número de série | `3BD403F27E57` | `46E105847E57` |
| E-mail | `test-24a60e4a5c@example.com` | `test-66e9ee302e@example.com` |
| `boot_id` | `0539c356-e63b-4803-92a0-6810812dc583` | `4f13ce4d-c3a7-4133-a41f-a6617411622e` |

## Por onde a biblioteca os lê

| Identificador | Chamada | Um aplicativo comum recebe? |
|---|---|---|
| Android ID | `Settings.Secure.getString(…, "android_id")` | sim |
| Publicidade | `AdvertisingIdClient.getAdvertisingIdInfo(…).getId()` | sim |
| App Set ID | `AppSet.getClient(…).getAppSetIdInfo()` e `Tasks.await` | sim |
| GSF ID | `ContentResolver.query` em `content://com.google.android.gsf.gservices` | sim |
| DRM | `MediaDrm.getPropertyByteArray("deviceUniqueId")`, ou `AMediaDrm` no nativo | sim |
| IMEI | `TelephonyManager.getImei`, `getDeviceId` | não: `SecurityException` desde o Android 10 |
| IMSI | `TelephonyManager.getSubscriberId` | não, idem |
| Chip | `TelephonyManager.getSimSerialNumber` | não, idem |
| Número de série | `Build.getSerial` | não, idem. No Android 6, sim, também em `ro.serialno` |
| E-mail | nenhuma: só em Go, por `e.Owner().Email` | não |
| `boot_id` | arquivo `/proc/sys/kernel/random/boot_id` | sim |

Para os que são recusados chegarem à biblioteca, ligue `Config.PhoneState`.

Em Go, todos de uma vez, para conferir o que ela recebeu:

```go
o := e.Owner()
fmt.Println(o.AndroidID, o.AdvertisingID, o.AppSetID, o.GSFID)
fmt.Printf("%x\n", o.DRMID)
fmt.Println(o.IMEI, o.IMSI, o.ICCID, o.Serial, o.Email, o.BootID)
```

## Quando mudam

| O que acontece | O que muda |
|---|---|
| Rodar de novo, noutro dia ou noutro computador | nada |
| O aparelho da conta reinicia, cerca de uma vez por semana | só o `boot_id` |
| Trocar o ID da conta, mesmo que só uma maiúscula | todos |
| Trocar o modelo do aparelho da conta | todos |
| Carregar um APK assinado por outra chave, do Android 8 em diante | só o Android ID |

Dois aplicativos de quem assina com chaves diferentes veem Android IDs diferentes na mesma conta, como num
aparelho de verdade.

## Os que são iguais para todos

O Android não deixa um aplicativo comum ver estes, e a lib devolve o mesmo que ele devolveria:

| O quê | Valor |
|---|---|
| Endereço físico do Wi-Fi (MAC) | `02:00:00:00:00:00`; em `NetworkInterface`, nulo |
| Nome e endereço da rede Wi-Fi | `<unknown ssid>` e `02:00:00:00:00:00` |
| MEID | nulo: é de redes que não existem mais |
| Número de telefone | recusado; com permissão, vazio |

Os números do processo não são identificadores da conta, mas também saem dela: PID, processo pai, usuário do
aplicativo (`Process.myUid`) e a pasta de instalação do APK. Estão em
[CONTAS.md](CONTAS.md#o-aplicativo-e-o-processo).

## Os sinais indiretos

Não são identificadores, mas há bibliotecas que os combinam para reconhecer um aparelho. Variam de uma conta para outra só
onde variam entre aparelhos de verdade, e `stat`, `statx`, `statfs`, `/proc/self/maps`, `/proc/self/mountinfo` e o Java dizem o
mesmo:

| Sinal | Entre contas com o mesmo modelo | Como é |
|---|---|---|
| Datas dos arquivos do sistema | iguais | 1º de janeiro de 2009, como o Android grava as suas imagens; os módulos em `/apex`, 1970 |
| Datas de `/data` e das pastas de fotos e downloads | diferentes | de quando o aparelho começou a ser usado ou foi mexido por último |
| Pasta de dados do aplicativo | diferentes | da instalação dele |
| Pasta onde o aplicativo está instalado | diferentes | da última atualização; as bibliotecas dentro dela são de 1981, como vêm no APK |
| Número dos arquivos (`st_ino`) | iguais em `/system`, diferentes em `/data` | o das bibliotecas é o mesmo em `maps` |
| Número do dispositivo (`st_dev`) | iguais | o da partição, o mesmo de `mountinfo` |
| Número do sistema de arquivos (`f_fsid`) | iguais no sistema; em `/data`, só diferem em `ext4` | em `f2fs` e `erofs` sai do número do dispositivo |
| Dono das pastas | iguais | `system` em `/data/app`, o usuário do aplicativo na pasta dele |

Um arquivo que a biblioteca cria ou muda recebe a data daquele momento. Sem `Config.Unit`, tudo isto fica como era: as
datas são de quando o aparelho foi ligado, e as pastas do aplicativo não existem até serem criadas.

## Os que a lib não gera

A pergunta vai para o seu tratador, ou a biblioteca fica sem resposta:

- nome e endereço do Bluetooth, localização e antenas de celular;
- contas do Google no aparelho (a lista vem vazia);
- o ID de instalação do Firebase e outros que o próprio aplicativo cria e guarda em arquivo;
- Play Integrity e atestado de chaves, que dependem de segredos do chip de cada aparelho.

## Os que são sorteados a cada vez

`UUID.randomUUID`, `SecureRandom`, `getrandom`, `/proc/sys/kernel/random/uuid` e as sessões de DRM mudam a cada
execução, como num aparelho. Só se repetem com `Config.RandSeed`, para um teste que precise disso.

## Amostragem

O começo do Android ID, da publicidade, do App Set ID, do DRM e do número de série se espalha por igual entre as
contas: conferido em 8.000, no primeiro e no segundo dígito. Para dividir contas por qualquer um dos IDs, inclusive
os de começo ou fim fixo, use um resumo do valor inteiro:

```go
h := sha256.Sum256([]byte(o.AndroidID))
grupo := binary.BigEndian.Uint64(h[:8]) % 100
```
