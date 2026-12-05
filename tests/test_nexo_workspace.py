import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
WORKSPACE = ROOT / "nexo-workspace"
NC_APP = ROOT / "nextcloud/apps/nexo_workspace"
MENU_SCRIPTS = (
    ROOT / "nextcloud/poblar-menu-entrypoint.sh",
    ROOT / "nextcloud/poblar-menu.sh",
    ROOT / "nextcloud/tenants-oidc-setup.sh",
)


class IconosDelMenuTest(unittest.TestCase):
    def test_los_scripts_usan_la_clase_correcta_de_appdata(self):
        for script in MENU_SCRIPTS:
            texto = script.read_text(encoding="utf-8")
            self.assertIn("\\OCP\\Files\\AppData\\IAppDataFactory::class", texto, script.name)
            # La clase antigua no existe: hacia que el script terminara sin
            # copiar ningun icono y el menu mostrara el globo generico.
            self.assertNotIn("\\OCP\\Files\\IAppDataFactory::class", texto, script.name)

    def test_los_iconos_se_copian_con_version_y_se_verifican(self):
        for script in MENU_SCRIPTS:
            texto = script.read_text(encoding="utf-8")
            self.assertIn("'v2'", texto, script.name)
            self.assertIn("-v2.svg", texto, script.name)
            self.assertIn("-v2-dark.svg", texto, script.name)
            # Verificacion fisica: External Sites sustituye en silencio un
            # icono ausente por external.svg (el globo generico).
            self.assertIn("falta el icono fisico", texto, script.name)

    def test_el_menu_usa_los_iconos_versionados(self):
        for script in (MENU_SCRIPTS[0], MENU_SCRIPTS[1]):
            texto = script.read_text(encoding="utf-8")
            self.assertIn("nexo-telefonia-v2.svg", texto, script.name)
            self.assertIn("nexo-videoconferencia-v2.svg", texto, script.name)
            self.assertIn("nexo-chat-v2.svg", texto, script.name)
            self.assertIn("nexo-asistente-v2.svg", texto, script.name)
        # El menu por empresa construye el nombre a partir del servicio.
        setup = MENU_SCRIPTS[2].read_text(encoding="utf-8")
        self.assertIn('"nexo-$service-v2.svg"', setup)
        self.assertIn("'nexo-asistente-v2.svg'", setup)


class AppDeLayoutEmbebidoTest(unittest.TestCase):
    def test_la_app_registra_un_middleware_global(self):
        application = (NC_APP / "lib/AppInfo/Application.php").read_text(encoding="utf-8")
        self.assertIn("registerMiddleware(EmbeddedLayoutMiddleware::class, true)", application)
        info = (NC_APP / "appinfo/info.xml").read_text(encoding="utf-8")
        self.assertIn("<id>nexo_workspace</id>", info)

    def test_el_middleware_cambia_el_layout_en_origen(self):
        middleware = (NC_APP / "lib/Middleware/EmbeddedLayoutMiddleware.php").read_text(encoding="utf-8")
        # La cabecera se retira en beforeOutput, sobre el HTML ya renderizado
        # (nonce de la CSP, estados iniciales y scripts completos): cambiar a
        # RENDER_AS_BASE deja las apps rotas (Files y Dashboard no arrancan).
        self.assertIn("function beforeOutput", middleware)
        self.assertIn("preg_replace", middleware)
        self.assertIn("Sec-Fetch-Dest", middleware)
        # El layout user reserva el alto del topbar para posicionar el
        # contenido: sin anularlo queda un hueco azul sobre la app.
        self.assertIn("--header-height:0px", middleware)
        # Nextcloud Office se publica en /apps/office/ con id interno
        # richdocuments: sin estas entradas la cabecera volveria a pintarse.
        self.assertIn("'office' => true", middleware)
        self.assertIn("'richdocuments' => true", middleware)
        # La app propia de administracion de empresa (sectores y usuarios)
        # tambien se abre en una pestana del shell.
        self.assertIn("'nexo_sync' => true", middleware)
        # Apps oficiales de trabajo compartido y pizarra.
        for app in ("'forms' => true", "'deck' => true", "'calendar' => true", "'whiteboard' => true"):
            self.assertIn(app, middleware)
        # No se sustituye la respuesta: el TemplateResponse llega entero al
        # Dispatcher (nonce y cabeceras finales de Nextcloud intactos).
        self.assertNotIn("renderAs(", middleware)
        self.assertNotIn("createElement", middleware)

    def test_la_app_se_monta_en_nextcloud_y_en_el_menu_init(self):
        compose = (ROOT / "docker-compose.yml").read_text(encoding="utf-8")
        self.assertIn(
            "./nextcloud/apps/nexo_workspace:/var/www/html/custom_apps/nexo_workspace:ro",
            compose,
        )
        entrypoint = (ROOT / "nextcloud/poblar-menu-entrypoint.sh").read_text(encoding="utf-8")
        self.assertIn("occ app:enable nexo_workspace", entrypoint)


class IframesEstablesTest(unittest.TestCase):
    def test_los_iframes_no_se_reinscriben_en_el_dom(self):
        script = (WORKSPACE / "static/app.js").read_text(encoding="utf-8")
        self.assertNotIn("placeFrames", script)
        self.assertNotIn("container.appendChild(frame)", script)
        self.assertEqual(script.count("el.frames.appendChild(frame)"), 1)
        self.assertIn("frame.style.left", script)
        self.assertIn("frame.style.width", script)

    def test_la_capa_de_frames_es_estable_en_el_shell(self):
        shell = (WORKSPACE / "templates/shell.html").read_text(encoding="utf-8")
        css = (WORKSPACE / "static/app.css").read_text(encoding="utf-8")
        self.assertIn('id="frames"', shell)
        self.assertEqual(shell.count('class="app-frame"'), 0)
        self.assertIn(".frames {", css)
        self.assertIn("position: absolute;", css)


class AiriPorEmpresaTest(unittest.TestCase):
    def test_el_catalogo_pide_el_realm_de_la_empresa(self):
        catalogo = (WORKSPACE / "apps.json").read_text(encoding="utf-8")
        self.assertIn('"url": "/airi/?tenant={tenant}"', catalogo)
        codigo = (WORKSPACE / "apps.go").read_text(encoding="utf-8")
        self.assertIn("url.QueryEscape(tenant)", codigo)

    def test_el_menu_por_empresa_apunta_a_airi_con_tenant(self):
        setup = (ROOT / "nextcloud/tenants-oidc-setup.sh").read_text(encoding="utf-8")
        self.assertIn("'/airi/?tenant=' . rawurlencode($name)", setup)
        # El id 6 queda reservado para el espacio de trabajo: es la pagina de
        # inicio y la entrada que Nginx oculta del menu.
        self.assertIn("$sites[6] = [", setup)
        self.assertIn("'Espacio de trabajo'", setup)
        self.assertIn('occ config:app:set core defaultpage --value="/docs/workspace/"', setup)


class AppsCompartidasTest(unittest.TestCase):
    def test_el_catalogo_incluye_formularios_tableros_calendario_asistencia_y_capacitacion(self):
        catalogo = (WORKSPACE / "apps.json").read_text(encoding="utf-8")
        for fragment in (
            '"id": "forms"',
            '"id": "deck"',
            '"id": "calendar"',
            '"id": "attendance"',
            '"url": "/{tenant}/attendance/"',
            '"id": "capacitacion"',
            '"url": "/{tenant}/training/"',
        ):
            self.assertIn(fragment, catalogo)

    def test_los_scripts_instalan_y_configuran_whiteboard(self):
        for script in (ROOT / "nextcloud/poblar-menu-entrypoint.sh", ROOT / "nextcloud/poblar-menu.sh"):
            texto = script.read_text(encoding="utf-8")
            self.assertIn("for app in forms deck calendar whiteboard", texto, script.name)
            self.assertIn("collabBackendUrl", texto, script.name)
            self.assertIn("jwt_secret_key", texto, script.name)
            self.assertIn("https://${NEXO_HOST", texto, script.name)


class UrlCanonicaDelWorkspaceTest(unittest.TestCase):
    """El espacio de trabajo vive en /docs/workspace/: la navegacion de primer
    nivel recibe la pagina de Nextcloud (topbar con el menu) reescrita por
    dentro, y el iframe de esa pagina recibe el shell Go."""

    def test_nginx_sirve_nextcloud_en_primer_nivel_y_shell_en_iframe(self):
        nginx = (ROOT / "nginx/conf.d/default.conf").read_text(encoding="utf-8")
        # Solo la navegacion de primer nivel se reescribe: el iframe del
        # wrapper pide la misma URL con Sec-Fetch-Dest: iframe y cae al shell
        # (asi no hay bucle de reescritura).
        self.assertIn('if ($http_sec_fetch_dest = "document")', nginx)
        self.assertIn("rewrite ^ /docs/apps/external/6 last;", nginx)
        self.assertIn("proxy_pass http://nexo-workspace:8080/;", nginx)

    def test_portada_y_dashboard_usan_la_url_canonica(self):
        setup = (ROOT / "nextcloud/tenants-oidc-setup.sh").read_text(encoding="utf-8")
        self.assertIn('defaultpage --value="/docs/workspace/"', setup)
        nginx = (ROOT / "nginx/conf.d/default.conf").read_text(encoding="utf-8")
        self.assertNotIn("return 302 https://$http_host/docs/apps/external/6;", nginx)
        self.assertIn("return 302 https://$http_host/docs/workspace/;", nginx)

    def test_el_shell_no_tiene_interfaz_propia_de_menu(self):
        shell = (WORKSPACE / "templates/shell.html").read_text(encoding="utf-8")
        self.assertNotIn("launcher", shell)
        self.assertNotIn('class="topbar"', shell)
        script = (WORKSPACE / "static/app.js").read_text(encoding="utf-8")
        self.assertNotIn("renderLauncher", script)
        self.assertNotIn("launcherToggle", script)
        css = (WORKSPACE / "static/app.css").read_text(encoding="utf-8")
        self.assertNotIn(".launcher {", css)
        self.assertNotIn("--topbar-height", css)


if __name__ == "__main__":
    unittest.main()
