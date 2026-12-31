# Vorticis Monitor

Programa para Windows de **consulta e monitoramento de documentos fiscais** — **NF-e, NFC-e, CT-e, MDF-e e NFS-e (ABRASF e Padrão Nacional)** — com janela própria, instalado sem exigir administrador, e integração com o ERP por API local.

Arquitetura completa (ERD, motor de regras, máquina de estados, endpoints): [`docs/ARQUITETURA.md`](docs/ARQUITETURA.md).

## Funcionalidades
- **Painel** com indicadores por situação, **notas emitidas x recebidas** (quantidade e valor autorizado por modelo, canceladas, rejeitadas, sem manifestação), documentos por dia (emitidas e recebidas) e tributos do período. As notas novas entram nas telas automaticamente, sem avisos.
- **Menu por tipo de documento** — NF-e/NFC-e, NFS-e e Transporte (CT-e/MDF-e) —, cada um com o seletor destacado **Emitidos | Recebidos | Todos** e a quantidade do período.
- **Consulta de documentos** com **filtro de período (De/Até)** em todas as telas, atalhos (hoje, 7/30 dias, mês, mês anterior, ano), busca por número/chave/CNPJ/nome, modelo e situação.
- **Relatórios** (relação de documentos, resumo de tributos, por fornecedor/cliente, por CFOP, manifestação das NF-e recebidas) exportados em **PDF, Excel XLSX e CSV**, com escolha dos **campos do relatório** (botão Campos mostra todos os campos para marcar/desmarcar, ou o × no título da coluna tira o campo; a escolha fica salva por relatório).
- **Salvar senha e login automático** (opcional, na tela de entrada): o computador guarda só uma credencial assinada de 180 dias, invalidada se a senha for trocada.
- **Botão Consultar único:** em cada tela, o botão azul **Consultar** busca as notas novas na SEFAZ (NF-e, inclusive autXML do contador) e/ou no Ambiente Nacional (NFS-e) e consulta o período — sem botões "Buscar agora" separados. A busca automática continua rodando em segundo plano.
- **Nomes dos arquivos:** PDF de NF-e "NF 123 - Fornecedor.pdf" e de NFS-e "NFS 66 - Fornecedor.pdf" (fornecedor = emitente/prestador; NFC, CT e MDF no mesmo padrão); XML e pedidos de PDF + XML pela chave de acesso.
- **Um documento ou um lote:** "Baixar XML" / "Baixar PDF" de uma nota baixam o arquivo direto; o ZIP é usado só para lotes. Todas as telas de consulta têm **Limpar filtros** (volta ao mês atual e tira pesquisa, modelo, situação e seleção).
- **XML e PDF em lote:** nas telas de consulta, os botões **XML em lote**, **PDF em lote** e **XML + PDF** geram um ZIP (organizado por modelo e movimento) com as notas marcadas ou, sem seleção, com todas as do filtro. **DANFE completo da NF-e** no leiaute oficial (canhoto, emitente com logotipo, chave com código de barras, destinatário, faturas, cálculo do imposto, transportador e volumes, produtos, ISSQN e dados adicionais; marca d'água para homologação/cancelada), DACTE/DAMDFE simplificados e **DANFSe v2.0 no leiaute oficial da NT SE/CGNFS-e nº 008/2026** (Anexo I; página única A4, Padrão Nacional ou ABRASF): identificação com QR Code de consulta pública, prestador/fornecedor, tomador/adquirente, destinatário e intermediário da operação, serviço prestado, ISSQN, tributação federal, **tributação IBS/CBS** (CST/cClassTrib, base, alíquotas e valores apurados), valor total com **Valor Líquido + IBS/CBS**, informações complementares (com os totais aproximados da Lei 12.741/2012) e canhoto; marca d'água CANCELADA e aviso "NFS-e SEM VALIDADE JURÍDICA" em homologação.
- **Filiais:** em Empresas › **Incluir filial**, informe o CNPJ da filial; sem certificado próprio, ela usa automaticamente o **certificado da matriz** (mesma raiz de CNPJ) na SEFAZ e no Ambiente Nacional da NFS-e.
- **Segundo plano na bandeja:** ao fechar a janela, o programa continua rodando no ícone perto do relógio (o monitoramento segue ativo) e reabre com um clique; "Sair" no menu do ícone encerra. Pode ser desligado em Configurações › Sistema. Na inicialização automática começa só na bandeja.
- **Monitoramento automático** (Configurações › Monitoramento): liga/desliga e define o intervalo da NF-e na SEFAZ (mín. 60 min) e da NFS-e no Ambiente Nacional (mín. 10 min); o programa verifica a cada minuto e consulta cada empresa no horário previsto, mostrando última/próxima consulta e o resultado por empresa.
- **Empresas em lista**, agrupadas por matriz e filiais, com pesquisa por CNPJ ou nome e **exclusão** de empresas/filiais (mantendo as notas no monitor sem vínculo ou excluindo-as junto). O seletor de empresa no topo mostra o CNPJ antes do nome e pesquisa enquanto você digita. A consulta é sempre de **uma empresa**; o programa abre na última empresa escolhida por cada usuário.
- **Usuários** (Configurações › Usuários): perfis Administrador, Fiscal e Consulta; editar, ativar/desativar, redefinir senha, excluir e último acesso. Cada usuário troca a própria senha pelo botão com o nome dele no topo.
- **Logotipo da empresa** (Empresas › Editar): impresso no DANFE das NF-e que ela emite (o DANFSe v2.0 usa só a logomarca oficial da NFS-e, como manda a NT 008).
- **Recebidos:** busca automática na SEFAZ (Distribuição DF-e) — só entram as NF-e em que a empresa é emitente ou destinatária (as notas em que ela é apenas transportadora ou autorizada a baixar o XML são ignoradas), manifestação do destinatário assinada e download do XML completo. Convive com outros monitores de notas que usam o mesmo CNPJ: respeita a regra de 1 hora da SEFAZ, detecta o bloqueio 656 causado por outro sistema e amplia o intervalo automaticamente.
- **NFS-e Nacional (ADN):** busca automática das NFS-e prestadas e tomadas no Ambiente de Dados Nacional (`GET /contribuintes/DFe/{NSU}?lote=true&cnpjConsulta=`), com o certificado da própria empresa, como **representante legal** (certificado digital e-CPF do sócio/responsável na Receita) ou por **procuração eletrônica** — cadastre o certificado em Configurações › Procuradores e representantes (ou direto em Empresas › Editar) e escolha o modo na empresa.
- **NF-e pelo certificado do contador:** a SEFAZ não aceita procuração para NF-e; com o certificado do procurador o monitor baixa as NF-e em que ele consta como **autorizado a obter o XML** (`autXML`) e importa só as das empresas cadastradas (Configurações › Procuradores e representantes, com a UF do procurador).
- **Backup automático** (Configurações › Backup): diário ou semanal para pendrive, rede ou pasta da nuvem — cópia consistente do banco em ZIP (mantém as últimas N) e espelho incremental dos XMLs, que nunca são apagados no destino. As notas ficam guardadas no monitor sem prazo, mesmo depois dos 90 dias de disponibilidade na SEFAZ.
- **Situação na SEFAZ** e **conferência fiscal** de cada documento (chave, CNPJ/IE, CFOP, NCM/CEST, ICMS, ST, DIFAL, IPI, PIS/COFINS, retenções, contingência).
- **Cadastro da empresa só pelo CNPJ:** dados da Receita Federal (BrasilAPI, CNPJ.ws, ReceitaWS) e Inscrição Estadual pelo Sintegra (via CNPJ.ws) ou pela **SEFAZ da UF com o certificado digital** — inclusive cadastrando direto a partir do arquivo do certificado.
- **Certificado digital** escolhido entre os **instalados no Windows** (e-CNPJ e e-CPF) ou pelo arquivo `.pfx`/`.p12` (inclusive arquivos codificados em ASN.1 BER com comprimento indefinido). Chave exportável → cópia criptografada no cofre (AES-256-GCM + DPAPI); não exportável → o monitor assina pelo próprio Windows (CNG), sem copiar a chave.

## Downloads (Releases / pasta `release/`)
São **duas versões separadas** — escolha uma:

| Versão | Arquivo | Para quê |
|---|---|---|
| **Instalador** | `instalador/VorticisMonitor-Setup-1.12.0.exe` | Instala o programa para o usuário atual — **não exige administrador** —, com atalhos, inicialização automática opcional e desinstalador. Dados em `%LOCALAPPDATA%\Vorticis\Monitor`. |
| **Portátil** | `portatil/VorticisMonitor-Portatil-1.12.0.exe` | Arquivo único, sem instalação: coloque numa pasta ou pendrive e abra. Dados na pasta `dados` criada ao lado do arquivo. |

`SHA256SUMS.txt` traz os hashes para conferência da integridade.

O Vorticis Monitor abre em **janela própria do Windows** (WebView2), sem usar o navegador. **NFS-e Nacional:** o ADN em produção só aceita certificado ICP-Brasil com a cadeia completa; o monitor ordena a cadeia do .pfx/Windows e baixa as ACs intermediárias que faltarem pelo endereço publicado no próprio certificado (AIA). Se o ADN recusar mesmo assim, a mensagem informa que o certificado foi recusado. Requisito: Microsoft Edge WebView2 Runtime, já incluído no Windows 10/11 atualizados. No primeiro uso, crie o administrador do programa, cadastre a empresa e **inclua o certificado** (instalado no Windows ou arquivo .pfx). Fechar a janela encerra o programa; abrir o atalho de novo traz a janela já aberta.

Dados: `%LOCALAPPDATA%\Vorticis\Monitor` (instalado) ou `dados\` ao lado do executável (portátil). Integração com ERP pela API local `http://127.0.0.1:8765/api/v1` (`X-API-Key` em Configurações › Integração) ou gravando XMLs na pasta `importar`.

Linha de comando: `VorticisMonitor.exe run | reset-senha LOGIN SENHA | version` · opções `--portatil`, `--minimizado`, `--sem-janela` (somente a API, sem interface). Opcional, como administrador: `service install|uninstall|start|stop` para rodar como serviço do Windows.

**Modo portátil** é ativado quando o nome do executável contém "portatil", quando existe o arquivo `vorticis.portatil` ao lado dele ou com `--portatil`. Nesse modo a chave que cifra o certificado fica na própria pasta (sem DPAPI), permitindo levá-la para outro computador — proteja a pasta.

## Integração pela rede
Para ERPs em outros computadores, marque **"Integração com ERP pela rede"** no instalador (a API passa a escutar em `0.0.0.0:8765`; o firewall pode exigir liberação da porta). HTTPS: informe `tls_cert` e `tls_key` em `config.json`.

## Compilar
Requer Go 1.24+ e NSIS 3 (`apt install nsis`):
```bash
./build.sh
```
Gera `dist/instalador/VorticisMonitor-Setup-<versão>.exe`, `dist/portatil/VorticisMonitor-Portatil-<versão>.exe` e `dist/SHA256SUMS.txt`.

## Testes e amostras
`go test ./...` · `python3 samples/gerar_amostras.py` gera XMLs fictícios (DIFAL correto, ST com erros, contingência SVC incorreta, devolução inválida, entrada para conciliação, NFS-e com retenções, CT-e).

## Aviso
A conferência fiscal é de apoio; tabelas de alíquotas, MVA e URLs de webservices são parâmetros de referência a revisar conforme a legislação vigente.
