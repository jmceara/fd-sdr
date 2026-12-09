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

Ordem de carga: `plotview.js`, `spectrum.js`, `waterfall.js`, o seu script de hospedeiro, ...,
`levels.js`, `period.js`, depois o Alpine.js.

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
