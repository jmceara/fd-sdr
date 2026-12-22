# Kit de plotagem (espectro e cascata)

*[English](../en/plotkit.md)*

`plotkit` é a única fonte do espectro e da cascata compartilhados pelas interfaces web feitas sobre esta
biblioteca: scripts, folha de estilo, marcação, traduções, o quadro binário de espectro e os ajustes de
exibição. As aplicações o usam; nunca o copiam.

## Lado Go

| Nome | O que é |
|---|---|
| `Overlay(arquivos)` | os arquivos web de uma página: os seus compostos com os do kit (veja abaixo) |
| `Params`, `Frame`, `AppendFrame`, `Pacer` | a consulta de `ws/spectrum`, o quadro binário (cabeçalho de 40 bytes, um byte por bin, reduzido por máximo à largura pedida) e a degradação por passo para clientes lentos |
| `Display` | a seção de níveis de uma configuração (`levels`, `spectrum_top_db`, `spectrum_range_db`, `waterfall_min_db`, `waterfall_max_db`, `waterfall_height_px`) com `Validate` |

O tratador do WebSocket é da aplicação: só ela sabe de onde vêm os quadros.

## Compondo a página

`Overlay` acrescenta os scripts do kit (`plotkit.Scripts`), junta as traduções do kit a
`locales/{en,pt,es}.json` e substitui estas linhas marcadoras dos seus arquivos:

| Marcador | Em | Vira |
|---|---|---|
| `<!--plotkit:plots-->` | `.html`, dentro de um elemento com `id="specWrap"` (classe `spec-wrap`) | barra de controles, abas de bandas, molde do painel |
| `<!--plotkit:popups-->` | `.html`, no fim do mesmo elemento | dica e menu de contexto |
| `<!--plotkit:settings-->` | `.html`, na sua página de configurações | as duas chaves da cascata |
| `/* plotkit:css */` | `.css` | as regras do kit |

Um script ou chave de tradução sua que colida com um do kit é erro.

Ordem de carga: `appstyle.js` (antes do script que inicia a sua página), `plotview.js`, `spectrum.js`,
`waterfall.js`, o seu script de hospedeiro, ..., `levels.js`, `period.js`, `setshell.js`, `identity.js`, depois o Alpine.js.

## Contrato do hospedeiro

Tudo abaixo é lido do global `AB`.

| Item | O kit espera |
|---|---|
| `AB.t(chave, params)` | o texto traduzido; as suas traduções precisam ter `status.no_device` |
| `AB.i18n.lang()`, `AB.i18n.apply(raiz)` | o idioma (`en`, `pt`, `es`) e a tradução de um painel clonado |
| `AB.lsGet(chave)`, `AB.lsSet(chave, valor)` | escolhas por navegador (chaves `ab-*`) que nunca lançam erro |
| `AB.api.wsUrl(caminho)` | a URL de `ws/spectrum?device&width&fps` (quadros binários; a página pode mandar `{"fps","width"}`) |
| `AB.app.onTab(fn)`, `AB.app.onStatus(fn)` | `fn` após troca de vista; `fn(status)` a cada consulta |
| `AB.app.advanced()` | se as bordas das bandas podem ser arrastadas |
| status | `{engine: {devices: [{id, state, mode, centre_hz, sample_rate}], channels: [{id, device, open}]}}`; `mode` `"scan"` para um receptor em varredura |
| `AB.events` (opcional) | `on(fn)`, `connected()`; quadros `{t:"lvl", dev, ch:{id:[nível, piso, aberto]}}`, `{t:"sq", ch, open}`, `{t:"plan"}`, `{t:"closed"}` |
| `AB.config.get()`, `AB.config.update(fn)` | promessas sobre o seu documento de configuração; o kit lê e grava a seção `display` (`levels.js`) |
| `AB.plotHost.active()` | se os gráficos estão na tela para alguém que pode vê-los |
| `AB.plotHost.loadMarkers()` | uma promessa dos canais desenhados sobre os gráficos: `[{id, label, freq_hz, advanced: {bandwidth_hz}, live: {device}}]` |
| `AB.plotHost.saveWidth(canal, larguraHz)` | uma promessa; o objeto do canal é o que `loadMarkers` entregou |
| `AB.plotHost.menu({hz, dev, marker})` | as entradas do menu do botão direito, `[{text, run}]`; vazio = sem menu |
| componente da página de configurações | `wfBands`, `wfLevel`, `saveWfBands()`, `saveWfLevel()` (só se usar o marcador de configurações) |
| variáveis CSS | `--radius-lg`, `--border`, `--accent`; classe `advanced` no body com `.adv` / `.adv-hide` |

O kit devolve `AB.spectrum`, `AB.waterfall`, `AB.levels`, `AB.PlotView`, `AB.viewWindow`,
`AB.zoomWindow` e o componente Alpine `abSpecBar`, e dispara os eventos de documento
`ab:spectrum-click`, `ab:spec-level`, `ab:wf-level` e `ab:peak`.

## Filtro de período (`period.js`)

Uma página que mostra contadores escolhe o período com `AB.period` (sem gráfico): hoje, um dia, mês ou
ano exato, uma faixa de horas de um dia, ou dois momentos, com um calendário de calor de uma contagem
por dia ou mês. Os horários são os locais do navegador.

| Chamada | O que faz |
|---|---|
| `AB.period.mount(el, o)` | desenha o filtro em `el`; devolve `{range(), redraw()}` |
| `o.key` | a chave de `AB.lsSet` onde a escolha fica guardada |
| `o.series(de, até, passo)` | uma promessa de `[{time, n}]` (`passo` = `day` ou `month`): as cores do calendário e da faixa de meses |
| `o.start()` | a `Date` da primeira contagem, ou `null` (os anos oferecidos) |
| `o.onChange(período)` | chamada após cada mudança |
| `AB.period.range(estado, agora)` | `{from, to, step, label}`: `step` é `hour` (um dia, uma faixa de horas, um período personalizado curto), `day` (um mês, um período personalizado longo) ou `month` (um ano) |

Usa `AB.t`, `AB.i18n.lang`, `AB.lsGet`, `AB.lsSet` e, quando existe, `AB.count(n)` para escrever um
número; os textos são as chaves `per.*` do kit e os estilos (`.period`, `.cal`, `.strip` e as caixas
de contador `.counters`, `.counter`, `.fam-h`, `.flabel`, `.since`) vêm com a folha de estilo do kit.
Precisa também das variáveis CSS `--surface2`, `--text`, `--text2`, `--text3`, `--radius`, `--danger`
e das classes do hospedeiro `.seg2`, `.field`, `.chips`, `.btn.sm`.

## Moldura de configurações (`setshell.js`)

Uma página de configurações usa `AB.setshell` para mostrar um painel por área com uma navegação ao lado
(uma fileira de abas quando a página tem menos de 900 px), uma busca em todas as configurações e uma
barra fixa **Cancelar / Aplicar / Salvar** com o seu estado: *Nenhuma alteração pendente*, *Alterado,
ainda não aplicado* ou *Aplicado, não salvo* (em uso agora, perdido ao reiniciar), e uma legenda de uma
linha. A página decide o que os botões fazem e quando o formulário mudou; a moldura desenha e chama.

| Chamada | O que faz |
|---|---|
| `AB.setshell.mount(raiz, o)` | transforma os filhos de `raiz` com a classe `set-sec` em painéis; devolve `{set(alterado, aplicado), refresh(), go(id), current()}` |
| uma seção | `class="card set-sec" data-sec="id" data-ic="ícone"`: o primeiro `h3` é o título, o `.desc` a linha abaixo; as configurações são os elementos `.field`, `.opt` e `[data-set-item]` |
| uma moldura escrita | a página pode escrever ela mesma `.set-content` (com as seções) e, se quiser, `.set-head`, `.set-nav`, `.unsaved`: então nada é movido, o que mantém no lugar as ligações de um framework como o Alpine.js |
| `o.key` | a chave de `AB.lsSet` onde o painel mostrado é lembrado |
| `o.apply()`, `o.save()`, `o.cancel()` | os botões (cada um pode devolver uma promessa; a barra fica ocupada até ela terminar) |
| `AB.setshell.state(alterado, aplicado)` | `{key, cancel, apply, save}`: a linha da barra e quais botões funcionam |
| `AB.setshell.matches(texto, q)` | a regra da busca: maiúsculas e acentos ignorados |

A navegação segue o layout da página (`data-layout` do elemento raiz, veja abaixo) e muda com ele: `sidebar` (ou
nenhum) uma coluna ao lado do painel, `standard` uma linha de abas acima dele, `accordion` cada área como um cabeçalho
que abre no lugar, `hub` uma grade de cartões (ícone, título, descrição) acima do painel, `wizard` passos numerados com
Anterior / Próximo abaixo do painel. Uma busca mostra todas as áreas que casam em todos eles.
`AB.setshell.layoutOf(v)` dá o estilo de um valor de layout.

Uma seção que a própria página esconde (o atributo `hidden` ou uma regra da sua folha de estilo, como uma
classe só do modo avançado) fica fora da navegação e da busca; chame `refresh()` depois de mostrar ou
esconder uma, ou depois de trocar o idioma (uma mudança da `class` do `body` já atualiza sozinha).
Os textos são as chaves `sb.*` do kit; usa `AB.t`, `AB.lsGet`, `AB.lsSet`, as variáveis CSS
`--surface`, `--surface2`, `--border`, `--accent`, `--text`, `--text2`, `--text3`, `--radius`, `--warn`
e as classes do hospedeiro `.card`, `.card-h`, `.card-b`, `.btn.sm`, `.btn.primary`, `.small`, `.muted`.

## Diálogo de renomear dongle (`identity.js`)

O diálogo do pacote `eeprom` (veja [Renomear um dongle](eeprom.md)): igual em todo aplicativo. O hospedeiro monta o handler HTTP
do pacote em `devices/identity` e chama `AB.identity.open({index, serial, name})` de um botão; convém deixar o botão desligado
enquanto `AB.identity.status()` responde `available: false` (falta o `rtl_eeprom`; o próprio diálogo então mostra a dica de
instalação do sistema e não oferece mais nada). A ordem do diálogo é a ordem das proteções: o servidor prova primeiro que o dongle
está livre; depois os riscos são ditos claramente e a pessoa digita o serial que o dongle terá; só então o EEPROM é gravado.
Depois ele pede para reconectar e confere.

| Chamada | O que faz |
|---|---|
| `AB.identity.status()` | promessa de `{available, os, hint, pending}` (guardado 20 s) |
| `AB.identity.open(o)` | o diálogo; promessa de `{renamed, serial}` quando fecha |
| `AB.identity.validate(form, ctx)`, `nextSerial(taken)`, `busyText(b)` | as regras puras, testadas sem navegador |

O `AB.api` do hospedeiro deve rejeitar com um erro que tenha `code` e `body` (a resposta decodificada); os textos `identity.*`
vêm com as traduções do kit.

## Aparência da página (`appstyle.js`)

`AB.appstyle` dá a todas as aplicações as mesmas escolhas de aparência: um tema de cores (`auto` = seguir o sistema,
`dark`, `light`, `radar`, `ocean`, `terminal`, `cyberpunk`, `nord`, `forest`, `modern`), um layout (`standard`,
`sidebar`, `accordion`, `wizard`, `hub`) e uma densidade (`comfortable`, `compact`). Elas vão para o elemento raiz como
`data-theme` (`light` ou `dark`, a família que a sua folha de estilo conhece), `data-palette` (o tema; a folha de estilo
do kit tem as paletas além de claro e escuro), `data-layout` e `data-density`.

| Chamada | O que faz |
|---|---|
| `AB.appstyle.start(prefixo)` | aplica a aparência; sozinha, as escolhas guardadas em `<prefixo>-theme`, `<prefixo>-layout`, `<prefixo>-density` (via `AB.lsGet`) |
| `AB.appstyle.set(tipo, valor)` | muda e guarda uma (`tipo` = `theme`, `layout` ou `density`); nada enquanto hospedada |
| `AB.appstyle.get(tipo)` | o valor em vigor |
| `AB.appstyle.bind(raiz)` | preenche e liga os `select[data-style="theme|layout|density"]` dentro de `raiz` (textos: as chaves `look.*` do kit) |
| `AB.appstyle.onChange(fn)` | `fn(tipo, valor)` depois de uma mudança, inclusive uma que vem do hospedeiro |
| `AB.appstyle.embedded()`, `hosted()` | o endereço pede o modo embutido (`embed=1`); a aparência vem de uma página hospedeira |

**Dentro de uma aplicação hospedeira.** Quando o endereço tem `embed=1` e a página está num frame da mesma origem, a
aparência é a do hospedeiro: os tokens de cor dele (`--bg`, `--surface`, `--surface2`, `--border`, `--accent`,
`--accent2`, `--danger`, `--warn`, `--success`, `--text`, `--text2`, `--text3`, `--shadow`, `--radius`, `--radius-lg`)
são copiados como propriedades inline, `data-theme` é a família do fundo dele e os atributos `data-layout` e
`data-density` dele são seguidos. Uma mudança no hospedeiro é seguida na hora; nada é guardado e `set` não faz nada. Sem
hospedeiro alcançável, vale o `theme=light|dark` do endereço.

**Layout Sidebar.** Envolva as abas e as páginas como `.app-row > .tabs + .app-body`: numa tela de pelo menos 900 px as
abas viram um menu ao lado do conteúdo que gruda sob a borda de cima e nunca rola sozinho; uma tela mais estreita mantém
a linha de abas. Os outros layouts mantêm as abas e mudam só a navegação das configurações (acima). **Densidade
compacta** aperta o texto e as caixas `.card-h`, `.card-b`, `.tabs button` e `.page-head`.
