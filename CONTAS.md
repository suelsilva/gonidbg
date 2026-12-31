# Um aparelho por conta

Como fazer cada conta dos seus testes ter sempre o mesmo aparelho, com a vida própria dele: a
bateria que carrega em horas diferentes a cada dia, a temperatura, o disco ocupado e o tempo
desde que foi ligado.

## Em resumo

1. **Ao criar a conta, sorteie o aparelho uma vez** com `DeviceFor`, a partir do ID da conta.
2. **Salve o nome dele** (`Device.Name`) junto da conta.
3. **Daí em diante, use sempre o nome salvo**, com `KnownDevice`.
4. **Passe o ID da conta em `Config.Unit`**, sempre igual.

O que se salva é só o nome. A rotina do aparelho não precisa ser guardada.

## O código

```go
package contas

import "github.com/sisi0318/gonidbg/emulator"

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

- **O ID tem de ser idêntico, letra por letra.** `ABC` e `abc` são contas diferentes. Escolha uma
  forma, como o UUID em minúsculas, e use sempre a mesma.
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

## Os dados do dono

Com `Config.Unit`, o aparelho também tem um dono: operadora, rede, ajustes e identificadores, todos
saídos do ID da conta e coerentes entre si. O Java, as propriedades do sistema e o código nativo
dizem a mesma coisa. Sem `Unit`, nada disto existe e a pergunta vai para o seu tratador de JNI. Ele,
aliás, é sempre ouvido primeiro: o que você já responde continua valendo.

| Grupo | O que o programa recebe |
|---|---|
| Identificadores | Android ID, ID de publicidade e `deviceUniqueId` do Widevine, **com a marca de teste** |
| IMEI, IMSI, chip, número de série | Recusados com `SecurityException`, como o Android faz desde a versão 10 |
| Operadora | Vivo, Claro ou TIM: nome, código, país, estado do chip; também em `gsm.*` |
| Rede | Wi-Fi em casa, rede móvel no caminho; interface e endereço iguais no Java e no nativo |
| Aplicativos | O próprio, instalado pela Play Store, e os poucos que qualquer um vê desde o Android 11 |
| Ajustes | Depuração desligada, brilho, tempo de tela, teclado do fabricante, bloqueio de tela |
| Pessoais | Localização e Bluetooth recusados, contas vazias: é um app sem essas permissões |
| `boot_id` | O mesmo enquanto o aparelho está ligado; outro quando ele reinicia, cerca de uma vez por semana |

Em Go, os mesmos valores para conferir no teste:

```go
o := e.Owner()
fmt.Println(o.AndroidID, o.AdvertisingID, o.Email, o.Carrier.Name, o.Wifi)
// 7e57e7d9d1de854c 7e577e57-5822-47a1-8653-015c22f316db test-e45cccc4c5@example.com TIM true
```

### A marca de teste

Os identificadores têm o formato e o tamanho dos verdadeiros, são únicos por conta e não mudam. Mas
todos começam por `7e57` ("test", em hexadecimal), e o e-mail é de `example.com`, domínio reservado
para exemplos. É de propósito: servem para exercitar a sua biblioteca, que lê, confere e calcula com
eles como faria com outros, e não para passar por aparelhos de clientes num serviço de terceiros.
Quem os vir num registro sabe que vieram de um teste.

O Android ID depende também de quem assinou o APK, como no Android 8 em diante: duas bibliotecas de
apps de donos diferentes veem valores diferentes na mesma conta.

### O que é estimado

A fatia de cada operadora, os horários de Wi-Fi, o nome exato da interface móvel, os ajustes e a
lista de aplicativos visíveis são plausíveis, e não medidos num aparelho. A rede é a do momento em que
o emulador é criado e não muda enquanto ele roda. Play Integrity e atestado de chaves não existem
aqui: dependem de segredos que só o chip de cada aparelho tem.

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
[PHONES.md](PHONES.md) (o que confirma cada modelo). O exemplo deste documento roda nos testes, em
`emulator/example_contas_test.go`.
