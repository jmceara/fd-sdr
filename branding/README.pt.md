# fd-sdr: logotipo e ícones

*[English](README.md)*

Toda imagem que identifica este programa sai desta pasta. Antes de pôr ou trocar um logotipo, ícone ou favicon em qualquer lugar, ache o lugar nas tabelas abaixo e copie o arquivo indicado.

A marca é um pulso de sinal que termina num ponto laranja, sobre ameixa; no nome, o pulso ocupa o lugar do hífen.

## Uso atual

| Lugar | Desta pasta | Para |
|---|---|---|
| Ícone dos executáveis do Windows | `app/app.ico` | `cmd/{sdrprobe,iqrec,adsbprobe}/winres/icon.ico` |
| Alto do README | `svg/logo-on-light.svg`, `svg/logo-on-dark.svg` | `README.md`, `README.pt.md` |

Um lugar que passa a usar ou deixa de usar uma imagem muda esta tabela na mesma mudança.

## Que arquivo usar em cada lugar, agora e no futuro

| Lugar | Arquivo |
|---|---|
| Página, documento ou tela clara | `svg/logo-on-light.svg` |
| Fundo escuro | `svg/logo-on-dark.svg` |
| Faixa estreita, como uma barra ou o alto de uma página | `svg/lockup-on-light.svg`, `svg/lockup-on-dark.svg` |
| Uma cor só: carimbo, gravação, camiseta | `svg/lockup-black.svg`, `svg/lockup-white.svg`, `svg/symbol-black.svg`, `svg/symbol-white.svg` |
| Executável, instalador e janela do Windows | `app/app.ico` |
| Aplicativo do macOS | `app/app.icns` |
| Atalho e pacote do Linux | `svg/icon.svg`, `png/icon-256.png` |
| Área de notificação do Windows | `app/tray-light-taskbar.ico` (barra clara), `app/tray-dark-taskbar.ico` (barra escura) |
| Página web ou aplicativo web instalável | tudo de `web/` |
| Tudo que aparece com 40 px ou menos | `svg/icon-small.svg`, `png/icon-16.png` a `icon-32.png`: redesenhados, porque o desenho completo vira borrão |
| Prévia de link, imagem social do repositório | `social/social-card-1280x640.png` |
| Foto de perfil | `social/avatar-512.png` |

## Regras

- Cor do programa: `#8c2a58`. O laranja `#ff9433` é o destaque.
- Não redesenhe, estique, recolora ou corte os arquivos. Deixe em volta do logotipo um espaço livre de pelo menos meia altura da letra "d".
- Use o logotipo de fundo claro só sobre claro e o de fundo escuro só sobre escuro.
- Nos textos da interface o programa mantém o nome escrito; o logotipo não substitui o título da página.
- Os arquivos são gerados e trocados em conjunto. Um tamanho ou formato que faltar é exportado do SVG, nunca ampliado de um PNG, e entra aqui e na tabela.
- As letras são da Instrument Sans (SIL Open Font License), já convertidas em desenho: nenhum arquivo de fonte é necessário.
