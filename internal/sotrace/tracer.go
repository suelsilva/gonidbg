// Package sotrace roda uma .so ARM, de 64 ou de 32 bits, no gonidbg e registra tudo o que ela pede para fora de si mesma: Java (JNI),
// funções de outras bibliotecas, kernel, arquivos, propriedades, registradores do processador e leitura de código.
//
// Os ganchos são ligados antes da primeira instrução da .so. Por isso aparecem também os pedidos feitos durante a
// carga (init_array e JNI_OnLoad), que se perdem quando a biblioteca é passada em Config.SOPath.
package sotrace

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/suelsilva/gonidbg/dvm"
	"github.com/suelsilva/gonidbg/emulator"
)

// Config diz o que rodar e com que respostas.
type Config struct {
	SOPath      string
	DexPath     string // APK ou classes.dex, opcional
	ProcessName string
	JNI         dvm.Jni   // respostas em Go; usadas quando Answers não tem a pergunta
	Answers     *Answers  // respostas de um arquivo
	Follow      bool      // sem resposta para um objeto comum, devolve um vazio para a .so seguir em frente
	Timeline    io.Writer // cada pedido, na ordem em que aconteceu
	// Device é o aparelho que o emulador diz ser: um nome de emulator.KnownDevices ou um arquivo .json no mesmo formato.
	// Vazio, é um Nexus 5X no Android 6 e um Motorola Edge 50 Pro no 14, no 15 e no 16.
	Device string
	// Android é a versão cujas bibliotecas rodam: 6, 14, 15 ou 16. 0 é a mais próxima da do aparelho ou, sem ele, 6.
	Android     int
	CallTimeout time.Duration
	Epoch       int64
	RandSeed    int64
	Unit        string // qual aparelho do modelo é este
	// WriteWindow é quantos bytes olhar em cada ponteiro que uma função recebe, para mostrar o que ela gravou ali.
	// 0 usa o padrão (256); negativo desliga.
	WriteWindow int
	// MemWrites liga o registro de cada escrita que o código da própria .so faz nas suas variáveis globais.
	MemWrites bool
	// Ordered guarda cada pedido em ordem, com o seu próprio resultado, para Report.Occurrences (o -ordem).
	Ordered bool
}

// writeWindow devolve o tamanho da janela de escrita, 0 se desligada.
func (c Config) writeWindow() uint64 {
	switch {
	case c.WriteWindow < 0:
		return 0
	case c.WriteWindow == 0:
		return 256
	}
	return uint64(c.WriteWindow)
}

// Tracer é uma .so carregada e observada. Não serve para uso concorrente.
type Tracer struct {
	cfg Config
	e   *emulator.Emulator
	ptr uint64 // bytes de um ponteiro: 8 ou 4
	log *eventLog

	main *emulator.Module
	last modRange // módulo da última instrução: evita procurar a cada uma

	jniStubs  map[uint64]bool
	vmStubs   map[uint64]string
	hostStubs map[uint64]string
	names     map[string]map[uint64]string // funções exportadas de cada módulo do sistema
	watch     map[uint64]string            // vigiadas mesmo quando quem chama é outra biblioteca do sistema
	stubHits  map[string]int

	pc         uint64
	prev, now  uint64 // em 32 bits: a instrução anterior e a atual, com o bit do Thumb
	inOurs     bool
	left       bool // saiu do código da .so desde a última instrução dela
	directSVC  bool
	lastCaller string
	calls      openCalls
	mod        *emulator.Module // o módulo da última instrução nossa
	jump       [2]uint64        // de onde e para onde foi o último desvio dentro do módulo
	mrs        *pendingMRS
	hook       *emulator.Hook   // para ler os registradores fora de onInsn
	files      map[int32]string // arquivos abertos
	jniSeen    bool             // jniRecorder já cuidou da chamada JNI em curso
	asked      *javaAsk         // a pergunta em curso que as respostas não resolveram
	lastD      [8]uint64        // D0 a D7 na última saída da .so

	inner innerMap // o que acontece dentro da .so

	code map[string]*codeMap
	fail error

	objects   map[*dvm.Object]*ObjectArg // os montados com obj:
	fieldSeen map[string]bool            // campos que a .so já procurou
	fieldKeys []string
	answered  map[string]*ObjectArg // os montados por uma resposta
}

// defaultAndroid é a versão de quem não escolhe. Os testes rodam também com as outras.
var defaultAndroid = 6

// apiLevels dá o número que o Android usa para cada versão que o gonidbg tem.
var apiLevels = map[int]int{6: 23, 14: 34, 15: 35, 16: 36}

// readDevice lê um aparelho pelo nome ou, se há um ponto nele, de um arquivo.
func readDevice(name string) (*emulator.Device, error) {
	read := emulator.KnownDevice
	if strings.ContainsAny(name, "./") {
		read = emulator.ReadDevice
	}
	d, err := read(name)
	if err != nil {
		return nil, fmt.Errorf("aparelho: %w (os que já vêm prontos: %s)", err, strings.Join(emulator.KnownDevices(), ", "))
	}
	return d, nil
}

// New prepara o emulador, sem rodar nada da .so. Load faz a carga.
func New(cfg Config) (*Tracer, error) {
	var device *emulator.Device
	if cfg.Device != "" {
		var err error
		if device, err = readDevice(cfg.Device); err != nil {
			return nil, err
		}
		for version, api := range apiLevels {
			if cfg.Android == 0 && device.NearestAPI() == api {
				cfg.Android = version
			}
		}
	}
	if cfg.Android == 0 {
		cfg.Android = defaultAndroid
	}
	if apiLevels[cfg.Android] == 0 {
		return nil, fmt.Errorf("não há Android %d: escolha 6, 14, 15 ou 16", cfg.Android)
	}
	t := &Tracer{
		cfg: cfg, log: newEventLog(cfg.Timeline),
		jniStubs: map[uint64]bool{}, vmStubs: map[uint64]string{}, hostStubs: map[uint64]string{},
		names: map[string]map[uint64]string{}, watch: map[uint64]string{}, stubHits: map[string]int{},
		calls: newOpenCalls(), inner: newInnerMap(), code: map[string]*codeMap{}, files: map[int32]string{},
		objects: map[*dvm.Object]*ObjectArg{}, fieldSeen: map[string]bool{}, answered: map[string]*ObjectArg{},
	}
	t.log.wantOcc = cfg.Ordered // ligado já aqui porque os pedidos começam na carga, dentro de Load
	ecfg := emulator.Config{
		DexPath: cfg.DexPath, ProcessName: cfg.ProcessName,
		JNI:         &jniRecorder{t: t},
		JNITrace:    lineWriter(t.onJNILine),
		Strace:      lineWriter(t.onSyscallLine),
		Logcat:      func(_ int, tag, msg string) { t.log.add(KindLog, tag, quote(msg), "", StatusOK) },
		Engine:      "interp", // o único que vê cada instrução sem depender de nada instalado
		ABI:         abiOf(cfg.SOPath),
		API:         apiLevels[cfg.Android],
		Device:      device,
		CallTimeout: cfg.CallTimeout, Epoch: cfg.Epoch, RandSeed: cfg.RandSeed, Unit: cfg.Unit,
	}
	if cfg.Answers != nil {
		ecfg.FileResolver = cfg.Answers.file
	}
	e, err := emulator.New(ecfg)
	if err != nil {
		return nil, fmt.Errorf("iniciar o emulador: %w", err)
	}
	t.e, t.ptr = e, uint64(e.PointerSize())
	if cfg.Answers != nil && len(cfg.Answers.Properties) > 0 {
		for k, v := range cfg.Answers.Properties {
			if v != fillMe {
				e.SetProperty(k, v)
			}
		}
	}
	return t, nil
}

// Emulator dá acesso ao gonidbg, para chamar funções ou pôr outros ganchos.
func (t *Tracer) Emulator() *emulator.Emulator { return t.e }

// Phase rotula os próximos pedidos (ex. "chamada 2: Classe.metodo"), para o relatório dizer de qual chamada é cada um.
func (t *Tracer) Phase(label string) { t.log.phase = label }

// Note registra, na ordem, um fato que a ferramenta mesma produziu: o retorno de uma chamada, o estado final de um campo.
func (t *Tracer) Note(kind Kind, name, value string) {
	t.log.result(t.log.add(kind, name, "", "", StatusOK), value)
}

// Close libera o emulador.
func (t *Tracer) Close() error { return t.e.Close() }

// Load liga os ganchos e só então roda a inicialização da .so. O relatório vale mesmo quando ela falha.
func (t *Tracer) Load() error {
	m, err := t.e.LoadModule(t.cfg.SOPath, filepath.Base(t.cfg.SOPath))
	if err != nil {
		return fmt.Errorf("carregar: %w", err)
	}
	t.main = m
	if err := t.indexStubs(); err != nil {
		return err
	}
	// Fim menor que o começo quer dizer "qualquer endereço", inclusive código que a .so gere na memória.
	if _, err := t.e.HookRange(1, 0, t.onInsn); err != nil {
		return err
	}
	if _, err := t.e.HookMemRead(1, 0, t.onRead); err != nil {
		return err
	}
	if t.cfg.MemWrites {
		if _, err := t.e.HookMemWrite(1, 0, t.onWrite); err != nil {
			return err
		}
	}
	t.log.phase = "carga"
	_, err = t.e.LoadLibrary(t.cfg.SOPath)
	t.fail = err
	if err == nil && t.e.PendingThreads() > 0 {
		// As threads criadas na carga rodam sozinhas num aparelho. Um erro nelas vai para o relatório, sem impedir a chamada.
		if _, terr := t.e.RunThreads(); terr != nil {
			t.fail = fmt.Errorf("threads criadas na carga: %w", terr)
		}
	}
	t.log.phase = "chamada"
	return err
}

// Do roda uma chamada (ou várias) à .so e, depois, as threads que ela tiver criado.
func (t *Tracer) Do(fn func(e *emulator.Emulator) error) error {
	err := fn(t.e)
	if err == nil && t.e.PendingThreads() > 0 {
		_, err = t.e.RunThreads()
	}
	if err != nil {
		t.fail = err
	}
	return err
}
