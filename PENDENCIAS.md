# O que fica para depois

O que ainda falta na simulação de uma conta ([CONTAS.md](CONTAS.md)) e de um aparelho ([ANDROID14.md](ANDROID14.md)), para
retomar sem ter de levantar tudo de novo. Escrito em 31 de dezembro de 2026. Ao terminar um item, tire-o daqui.

## Os próximos, por ordem

### 1. Sensores com movimento

**Hoje:** o aparelho está sempre parado numa mesa (`emulator/sensors.go`, `reading` e `atRest`), mesmo com a bateria
mostrando uso. Só a luz e a temperatura mudam com a hora.

**O que fazer:** o nível 2 abaixo, que já inclui o 1.

| Nível | O que é | Dificuldade |
|---|---|---|
| 1. Por situação | Parado, na mão, no bolso ou andando, conforme a rotina da conta; luz e proximidade acompanham | simples |
| 2. Coerente entre si | Acelerômetro, giroscópio, gravidade, aceleração linear, bússola e orientação descrevem o mesmo movimento, e os passos só aumentam desde que o aparelho foi ligado | média |
| 3. Como uma pessoa | Tremor da mão, jeito de andar, gestos | difícil: exige gravações de aparelhos reais |

**Por onde começar:** uma função só da hora e da semente, como em `emulator/habits.go`, que diga a situação e a orientação
do aparelho num instante. Todos os sensores saem dela. `Config.SensorReading` continua valendo primeiro.

**Pronto quando:** girar a gravidade pelo giroscópio der a gravidade seguinte; acelerômetro = gravidade + aceleração linear;
os passos nunca diminuírem; a tela em uso não coincidir com o aparelho parado a noite toda.

### 2. Comparar com um aparelho de verdade

Nada foi comparado com um celular na mão: só com sistemas oficiais, o código do Android e leituras publicadas. É o que mais
diria o que corrigir. Dá para fazer por ADB via Wi-Fi: rodar os mesmos testes no aparelho e no emulador e listar as
diferenças, sem copiar identificadores nem dados pessoais.

### 3. Usar identificadores de aparelhos da própria equipe

Os que a lib gera são de teste e se reconhecem ([IDENTIFICADORES.md](IDENTIFICADORES.md)). Quem precisar de outros pode ler os
dos seus próprios aparelhos e entregá-los pelo tratador de JNI. Falta fazer: o comando que os lê, o arquivo por aparelho
(fora do Git) e o tratador que o usa.

### 4. Guardar o que a biblioteca gravou numa conta

`e.AddFile` põe arquivos no emulador, mas não há função que devolva os que a biblioteca escreveu. Sem ela, uma conta que é aberta
e fechada a cada uso recomeça sempre do zero. Falta: uma função que liste os arquivos gravados, para guardá-los com a conta e
pô-los de volta na vez seguinte, com as mesmas datas.

## O que a lib não sabe responder

Nestes casos a pergunta vai para o tratador. Para resolver, falta uma fonte confiável:

| O quê | Quantos aparelhos |
|---|---|
| Câmeras | 18 de 171 |
| Taxa de atualização da tela | 38 de 171 |
| Nível de segurança do Widevine | 28 de 171 |
| Quantos chips o aparelho aceita | 50 de 171 |
| Versão exata do driver das placas Mali (o fim do texto) | todos os que têm Mali |
| Limites da placa de vídeo (`glGetIntegerv`) e capacidades de cada codec | todos |
| Versão dos outros aplicativos instalados | todos |
| Pilha de chamadas do Java, antenas de celular, localização, aplicativos que abrem um link | todos |

## O que é estimado

Horários de Wi-Fi, fatia das operadoras, ajustes, volume, sinal, aplicativos de fábrica, popularidade da maioria dos
aplicativos, versão do navegador embutido, numeração das câmeras, nome da interface móvel e a rotina da bateria.

## Detalhes menores

- As listas de arquivos do sistema (`assets/systems`) cobrem `framework`, `lib`, `lib64` e alguns programas. Faltam `/vendor`, `/odm`,
  `/system/etc`, `/system/app` e o resto de `/system/bin`; neste e em `/vendor`, o que um aplicativo vê depende também das regras
  do SELinux de cada sistema. `/proc/self/mountinfo` ainda não mostra `/system_ext` e `/product` como partições próprias.
- O catálogo ocupa 11,7 MB do executável e, compactado, ocuparia uns 2,3 MB. Não muda a memória em uso, porque só é lido o
  aparelho pedido, e abrir uma conta ficaria um pouco mais lento. Guardar os aparelhos já lidos foi testado e não compensa: gasta
  uns 30 MB a mais com 106 deles e quase não acelera.
- A rede não muda enquanto o emulador roda: vale a do momento em que ele é criado.
- Os números dos arquivos de `/system` são grandes demais para um sistema de verdade, embora estáveis por modelo.
- Listar a pasta de bibliotecas do aplicativo não mostra as que foram carregadas, embora `stat` as encontre.
- `libvulkan` não existe; só a versão é informada.

## Maiores, só se fizerem falta

- **Placa, câmera e som funcionando** (níveis 2 e 3 de mídia): hoje só informam o que o aparelho tem.
- **Mais modelos:** ficaram de fora os que não têm lista completa de sensores (Razr 40 e 40 Ultra, Edge 30 Fusion, Moto G23,
  POCO M4 5G, POCO X5 Pro, Redmi 12 5G), o Galaxy S26 Ultra (anuncia SVE2 e SME) e os tablets.

## Decidido que não entra

ART (rodar o código Java do aplicativo), Android 4.4 e iOS.
