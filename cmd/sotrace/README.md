# sotrace

Roda uma `.so` ARM de Android, de 64 ou de 32 bits (`arm64-v8a` ou `armeabi-v7a`), no
[gonidbg](../../README.en.md) e mostra tudo o que ela pede: Java (JNI), propriedades, arquivos, kernel,
processador, memória, hora, números aleatórios, bibliotecas, processos e rede.

É uma ferramenta de estudo. Use com `.so` sua ou que você tenha autorização para analisar.

## Usar

Na raiz deste repositório:

```bash
go build ./cmd/sotrace
```

1. Ver o que ela pede ao carregar e quais métodos oferece:

   ```bash
   ./sotrace lib.so
   ```

2. Chamar um método e gravar um arquivo com o que falta responder:

   ```bash
   ./sotrace -classe com/example/App -metodo sign -assinatura '(Ljava/lang/String;)[B' -modelo respostas.json lib.so str:abc
   ```

   Diga também o aplicativo e a conta, para o emulador responder o que é deles (nome, datas de instalação, quem instalou,
   Android ID, operadora...). O relatório tem uma DICA quando falta um destes:

   ```bash
   ./sotrace -android 14 -apk app.apk -unidade 'conta 1' -classe com/example/App -metodo sign -assinatura '(Ljava/lang/String;)[B' lib.so str:abc
   ```

3. Trocar cada `PREENCHER` pelo valor do aparelho de teste e rodar de novo com `-respostas respostas.json`. Repetir até não
   sobrar em FALTA RESPONDER só o que também falta no aparelho. [Como escrever cada valor](#respostas).

**Versão do Android.** A `.so` roda com as bibliotecas do Android 6. Com `-android 14`, `15` ou `16`, roda com as dessa versão e vê o que um app vê nela:
outras pastas, arquivos escondidos, mensagens de erro e endereços. Use a do aparelho com que for comparar:

```bash
./sotrace -android 14 lib.so
```

**Aparelho.** No Android 6 o emulador diz ser um Nexus 5X e, no 14, no 15 e no 16, um Motorola Edge 50 Pro vendido no Brasil. `-aparelho` troca tudo de uma
vez (propriedades, `Build`, kernel, processador e memória), por [outro que já vem pronto](../../ANDROID14.md#the-phones) ou por um
arquivo seu no [mesmo formato](../../assets/devices/motorola-edge-50-pro.json):

```bash
./sotrace -aparelho galaxy-a55 lib.so
./sotrace -aparelho meu-celular.json lib.so
```

Um nome de campo errado no arquivo é recusado, e uma `.so` de 32 bits também, se o aparelho for só de 64.

Os sensores e a tela também são os dele. O que a `.so` perguntar pelas funções do NDK sai em SENSORES E TELA, com o que cada
sensor mediu: o de um celular parado numa mesa.

São dados do modelo. O que é de um aparelho só (número de série, IMEI, `android_id`) aparece em FALTA RESPONDER, para você dar um valor de teste; com `-unidade`, o emulador
dá os dele, sempre os mesmos para aquela conta e com a marca de teste ([CONTAS.md](../../CONTAS.md)).

## Parâmetros, objetos e sequências

**Tipos.** A quantidade e o tipo de cada parâmetro são conferidos com a assinatura antes de rodar.

| Escreva | Tipo Java |
|---|---|
| `int:1` `long:1` `short:1` `byte:-1` `bool:true` `float:1.5` `double:1.5` | o de mesmo nome |
| `char:A`, `char:65` ou `char:0x41` | `char`; com um caractere só vale ele mesmo: `char:7` é o caractere 7 |
| `str:qualquer texto` | `String`, sem precisar de aspas |
| `hex:0a0b` | `byte[]` |
| `int[]:[1,2]` `str[]:[a,"b, c"]` | lista de qualquer tipo acima, menos `hex` |
| `obj:pacote/Classe{...}` | um objeto da classe |
| `nulo` | nulo, em texto, lista ou objeto |

**Objeto.** Os campos aceitam os mesmos tipos. Texto com vírgula, dentro do objeto ou de uma lista, vai entre aspas:

```bash
./sotrace -classe com/example/Session -metodo finish -assinatura '(Lcom/example/Ctx;)Ljava/lang/String;' lib.so \
  'obj:com/example/Ctx{usuario=str:"Silva, Ana",nonce=int:7,assinatura=str:,total=int:0}'
```

No fim, o relatório mostra cada campo declarado, inclusive os que o método gravou de volta. Por isso, declare também os de saída,
com um valor inicial qualquer. Um campo que a `.so` procura pela classe mãe acha o valor dado no objeto.

**O próprio objeto (`this`).** Num método que não é static, use `-this 'obj:...'` para dar os campos dele, ou só `-instancia`.

**Sequência de chamadas num trace só.** Muitos fluxos só fecham depois de um setup; descreva a sequência num `-script`:

```json
[
  {"classe":"com/example/Session","metodo":"setup","assinatura":"(I)V","args":["int:100"]},
  {"classe":"com/example/Session","metodo":"load","assinatura":"(Lcom/example/Ctx;)V","args":["obj#ctx:com/example/Ctx{nonce=int:7}"]},
  {"classe":"com/example/Session","metodo":"finish","assinatura":"(Lcom/example/Ctx;)Ljava/lang/String;","args":["@ctx"]}
]
```

```bash
./sotrace -script chamadas.json lib.so
```

- `obj#ctx:` dá um nome ao objeto, e `@ctx` usa o mesmo nas chamadas seguintes, com o que já foi gravado nele.
- `"instancia": true` roda no `this` da classe, criado uma vez e reusado. `"this": "obj:..."` ou `"this": "@nome"` escolhe qual.
- `"funcao"` chama uma função exportada, no lugar de `"classe"`, `"metodo"` e `"assinatura"`.
- Tudo é conferido antes de rodar, e a sequência para na primeira chamada que falhar.

**Diff entre dois ambientes.** Com `-ordem arquivo.json`, cada pedido é gravado na ordem exata, com o seu próprio valor
(retorno de cada JNI, campo lido, propriedade, conteúdo de arquivo e o retorno de cada chamada). O `sotrace` roda só no
emulador; o baseline do aparelho real precisa vir de outra ferramenta (Frida, por exemplo), gravado no mesmo formato.

Compare com o `-comparar`, que ignora a numeração e aponta a primeira divergência:

```bash
./sotrace -ordem base.json ... lib.so       # ambiente A (ou o baseline convertido do aparelho)
./sotrace -comparar base.json ... lib.so    # ambiente B: diz o primeiro pedido em que os dois diferem
```

Ele só responde "iguais" quando nenhum valor mudou. Um número na faixa de memória do emulador costuma ser endereço, que pode
mudar sem querer dizer nada; por isso não conta como divergência, mas aparece em CONFERIR, porque também pode ser um valor. Vai
para lá também o que mudar nos registradores de uma função desconhecida, que podem ser parâmetros ou sobras. O que é lido do
processador e o que está dentro de um texto sempre contam. Fixe `-hora` e `-semente` nos dois lados.

Num baseline vindo do aparelho, escreva `<endereço>` no lugar de cada endereço de memória: os dele ficam em outras faixas.

## Respostas

Exemplos: [respostas.json](../../internal/sotrace/testdata/respostas.json) e [listas.json](../../internal/sotrace/testdata/listas.json). O arquivo é conferido
antes de rodar, e o valor segue o tipo que a pergunta devolve:

| Devolve | Escreva |
|---|---|
| número, `boolean` | `42`, `1.5`, `true` |
| `String` | `"texto"`, sempre como está |
| lista | `[1, 2]` ou `["a", "b"]` |
| `byte[]` | `"hex:0a0b"` |
| objeto com campos | `"obj:a/b/Info{v=int:9}"`: o mesmo objeto em todas as vezes, com o que a `.so` gravar nele |
| objeto vazio | `{"classe": "a/b/Info"}`: um novo a cada vez |
| nulo mesmo | `null` |

`./sotrace -h` lista as outras opções, como `-janela` (o que a função grava) e `-mem` (escritas nas globais).

No relatório, `!` marca o que voltou vazio, e `lib.so+0x1234` é o endereço de quem pediu, para abrir no IDA ou no Ghidra.
Os arquivos gerados podem trazer identificadores e tokens: não os coloque no Git.

## Que valores ele mostra

- Java: parâmetros e resposta, e o conteúdo de textos e listas.
- Kernel: o que foi lido, escrito ou preenchido (conteúdo de arquivo, hora, dados do sistema, endereço de rede).
- Funções das bibliotecas: parâmetros e retorno das descritas em `funcs.go` e `plainfuncs.go`. Das outras, os quatro primeiros registradores
  (`x0` a `x3`, ou `r0` a `r3` em 32 bits), os `float` e `double` que a `.so` preparou (`d0`...) e o retorno; os que a função não
  usa trazem sobras.
- **Bibliotecas que vêm junto com a sua**, na mesma pasta: as chamadas a elas aparecem como as das bibliotecas do Android.
- **O que uma função grava na memória** que recebeu por ponteiro, como `memcpy` ou uma desconhecida: o `sotrace` fotografa cada ponteiro na
  entrada e compara na saída (linha "gravou"). A janela é de 256 bytes; mude com `-janela` ou desligue com `-janela 0`.
- **Cada escrita nas variáveis globais da .so** (`-mem`): o estado que uma lib guarda entre um passo e outro. É mais lento.
- **Campos de um objeto Java** passado com `obj:`: os valores de entrada e o estado final de cada campo após a chamada.
- **O mapa das chamadas internas**: de onde saiu, para onde foi e quantas vezes ([abaixo](#chamadas-internas)).
- **A ordem exata, com o valor de cada pedido** (`-ordem`): para comparar dois ambientes chamada a chamada.

Na tela, valores longos e pedidos muito repetidos saem resumidos. O `-json` guarda mais, e o `-linha`, cada chamada na ordem.

## Chamadas internas

A seção CHAMADAS INTERNAS mostra como a `.so` vai de um lugar a outro dela mesma, com o destino que foi usado de verdade:

```
  chamada calculada: 2 (ao todo, 5x)
    lib.so+0x740 -> lib.so+0x6f8 first  x3
    lib.so+0x740 -> lib.so+0x704 second  x2
```

| Tipo | O que é |
|---|---|
| chamada calculada | o destino estava num registrador (`BLR`, `BLX`): no IDA ou no Ghidra costuma aparecer sem destino |
| volta disfarçada | um `RET` para um lugar a que nenhuma chamada tinha de voltar |
| desvio calculado | um `BR` ou `BX` sem volta: um `switch`, a última chamada de uma função ou o controle de um código embaralhado |
| chamada | o destino está na própria instrução (`BL`) |

O texto traz as 15 mais repetidas de cada tipo, e o `-json`, todas, em `chamadas_internas`. O nome só aparece se a `.so` o traz. Uma
chamada que passa pela PLT sai com o destino final; se ele é de outra biblioteca, está entre os pedidos, e não aqui.

- Só há o que rodou: outros parâmetros podem levar a outros destinos.
- Um desvio direto (`B`) não aparece, mesmo quando é a última chamada de uma função: ele não se distingue de um laço.
- Uma exceção de C++ tratada dentro da `.so` pode aparecer como volta disfarçada.

## O que ele não vê

- O caminho que não rodou. O fim do relatório lista o que existe na `.so` e não foi usado; rode com entradas diferentes.
- O cálculo interno da `.so`: ele mostra o que entra e sai dela, e não cada conta. Para isso, o trace de instruções do
  gonidbg (`e.TraceWith`) percorre tudo, mas gera um arquivo enorme.
- Se a resposta é a do seu aparelho: só comparando com ele. O que é do emulador sai numa seção própria do relatório.
- Com certeza, os reais de uma função que não está em `funcs.go` nem em `plainfuncs.go`: ele mostra os que a `.so` preparou logo antes,
  e um parâmetro que vale zero pode não aparecer.
- Numa `.so` de 32 bits, os reais de uma função desconhecida: eles vão nos mesmos registradores dos inteiros (`r0` a `r3`), e um
  `double` aparece partido em dois números. Também não há como saber onde há código Thumb no que não rodou, então a lista de
  chamadas diretas ao kernel que não rodaram é uma boa aproximação, e não uma certeza.

## 32 bits

O tipo da `.so` é descoberto pelo arquivo, e tudo funciona do mesmo jeito. O que muda no relatório:

- Os endereços saem sem o bit que marca código Thumb: `lib.so+0x1234` é o que se procura no IDA ou no Ghidra.
- O processador só deixa ler o relógio (`cntvct`). O modelo e os recursos vêm de `getauxval` e de `/proc/cpuinfo`.
- As chamadas ao kernel que têm nome antigo, como `open` e `_llseek`, aparecem com o nome da que faz o mesmo em 64 bits.
- Um `-ordem` do Android 6 não serve de comparação para os outros: o sistema responde outras coisas.
- Um `-ordem` de 64 bits não serve de comparação para uma `.so` de 32: elas chamam funções diferentes da libc.

## Quem responde o quê

1. O seu arquivo de `-respostas`.
2. O que ele não tem, a biblioteca Java do gonidbg: `String`, `HashMap`, `MessageDigest`, `Cipher` (AES e RSA), `Signature`, `Context` e
   outros. O relatório mostra o valor que a `.so` recebeu, inclusive as chaves que ela usar.
3. O que ninguém sabe volta vazio e aparece em **FALTA RESPONDER**.

Em **VEIO DO EMULADOR, E NÃO DO SEU APARELHO** ficam os valores que descrevem um aparelho, como o modelo e a versão do Android: são do aparelho que o
emulador diz ser, com o nome ao lado do título, e entram na assinatura se a `.so` os usar. O `-modelo` já os inclui para você preencher. Respondendo a propriedade
(`ro.product.model`), o campo Java que sai dela (`Build.MODEL`) acompanha.

Uma resposta do arquivo vale sempre, mesmo `0`, `false` ou `null`. Nas respostas escritas em Go (`Config.JNI`), esses valores dão a vez à
biblioteca, a não ser que o código chame `vm.Answered()` antes de devolvê-los.

## Como o código se divide

O comando está em `cmd/sotrace`, e o resto em `internal/sotrace`, que só usa a API pública do gonidbg (`emulator` e `dvm`).

| Arquivo | O que faz |
|---|---|
| `tracer.go` | configuração, carga e chamadas |
| `insn.go` | o que acontece em cada instrução: desvios, `SVC`, `MRS` |
| `arm32.go` | o que só vale para 32 bits: desvios em ARM e Thumb, parâmetros do kernel |
| `calls.go` | chamadas abertas: a que cada volta corresponde |
| `inner.go` | o mapa das chamadas internas |
| `modules.go`, `memory.go` | de quem é cada endereço; leituras, escritas e o que uma função gravou |
| `jni.go`, `kernel.go`, `funcs.go`, `plainfuncs.go` | traduzir cada pedido e o seu resultado |
| `args.go`, `values.go`, `objects.go`, `answers.go` | ler os parâmetros, os objetos e as respostas |
| `events.go`, `report.go`, `compare.go` | guardar, mostrar e comparar |
| `cmd/sotrace` | o comando |

## Testar

```bash
go test ./internal/sotrace ./cmd/sotrace
SOTRACE_ANDROID=14 go test -count=1 ./internal/sotrace ./cmd/sotrace   # tudo de novo, no Android 14 (ou 15, ou 16)
```

`TestRandomPrograms` gera programas em C ao acaso, compila cada um de 14 formas, em 64 bits, ARM e Thumb, e confere pedido a pedido.
Precisa do NDK, e sem ele é pulado. Depois de mexer em `insn.go`, `arm32.go` ou `calls.go`, faça uma busca maior:

```bash
go test ./internal/sotrace -run TestRandomPrograms -programas 100 -primeiro 5000
```

`fuzz_test.go` ataca os leitores de texto; por exemplo, `go test ./internal/sotrace -run xxx -fuzz '^FuzzParseArg$' -fuzztime 30s`

`TestLosesNoCall` compara as contagens com as do gonidbg, medidas sem o sotrace. As `.so` de `internal/sotrace/testdata/` são compiladas dos
`.c` ao lado, com o comando que está no começo de cada um; as de 32 bits ficam em `arm32/`, na mesma pasta.
