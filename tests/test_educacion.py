"""Pruebas del generador para instituciones educativas (tenants con org_type
"educacion"): reglas de colegio, validaciones y salidas generadas."""
import importlib.util
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("nexo_tenant", ROOT / "scripts" / "nexo-tenant.py")
tenant_tool = importlib.util.module_from_spec(spec)
sys.modules["nexo_tenant"] = tenant_tool
spec.loader.exec_module(tenant_tool)


def edu(**extra):
    base = {"name": "col", "display_name": "Colegio Demo", "org_type": "educacion",
            "institution_kind": "colegio", "ai_provider": None, "range_prefix": 3,
            "services": ["aula", "chat", "telefonia", "videoconferencia"]}
    base.update(extra)
    return base


class ValidacionTest(unittest.TestCase):
    def test_registro_actual_es_valido(self):
        registry = json.loads((ROOT / "tenants/registry.json").read_text(encoding="utf-8"))
        for tenant in registry["tenants"]:
            tenant_tool.validate_organization(tenant)

    def test_aula_solo_en_educacion(self):
        with self.assertRaises(Exception):
            tenant_tool.validate_organization({"name": "emp", "services": ["aula", "chat"]})

    def test_tipo_de_institucion_solo_en_educacion(self):
        with self.assertRaises(Exception):
            tenant_tool.validate_organization({"name": "emp", "institution_kind": "colegio", "services": ["chat"]})

    def test_colegio_exige_ia_desactivada_o_apta_para_menores(self):
        with self.assertRaises(Exception):
            tenant_tool.validate_organization(edu(ai_provider=["groq"]))
        tenant_tool.validate_organization(edu(ai_provider=["groq"], ai_minors_ok=True))
        tenant_tool.validate_organization(edu(ai_provider=None))

    def test_institucion_superior_puede_usar_ia(self):
        tenant_tool.validate_organization(edu(institution_kind="superior", ai_provider=["groq"]))


class ServiciosDelProveedorTest(unittest.TestCase):
    """El proveedor decide qué servicios usa cada organización (campo services)."""

    def test_servicios_por_defecto_segun_el_tipo(self):
        empresa = tenant_tool.tenant_services({"name": "emp"})
        self.assertNotIn("aula", empresa)
        self.assertEqual(empresa, {"chat", "telefonia", "videoconferencia", "capacitacion"})
        self.assertIn("aula", tenant_tool.tenant_services({"name": "ins", "org_type": "educacion"}))
        tenant_tool.validate_organization({"name": "emp"})

    def test_cada_servicio_aparece_solo_si_esta_contratado(self):
        locations = {"chat": "/element/", "telefonia": "/voip/", "videoconferencia": "/jitsi/",
                     "capacitacion": "/training/", "aula": "/aula/"}
        base = ["chat", "telefonia", "videoconferencia", "capacitacion"]
        casos = [({"name": "emp", "display_name": "Emp", "range_prefix": 5}, ["chat"]),
                 ({"name": "emp", "display_name": "Emp", "range_prefix": 5}, ["telefonia", "capacitacion"]),
                 ({"name": "ins", "display_name": "Ins", "range_prefix": 6, "org_type": "educacion"}, ["aula"]),
                 ({"name": "ins", "display_name": "Ins", "range_prefix": 6, "org_type": "educacion"}, ["aula"] + base)]
        original = tenant_tool.TENANTS
        try:
            for tenant, services in casos:
                with tempfile.TemporaryDirectory() as tmp:
                    tenant_tool.TENANTS = Path(tmp)
                    item = dict(tenant, services=services)
                    tenant_tool.validate_organization(item)
                    tenant_tool.render_keycloak(item)
                    tenant_tool.render_nginx(item, 9)
                    name = item["name"]
                    nginx = (Path(tmp) / f"nginx/tenant-{name}.conf").read_text(encoding="utf-8")
                    realm = json.loads((Path(tmp) / f"{name}/keycloak/realm.json.template").read_text(encoding="utf-8"))
                    groups = {g["name"] for g in realm["groups"]}
                    for service, path in locations.items():
                        contratado = service in services
                        self.assertEqual(f"location /{name}{path}" in nginx, contratado, (name, services, service))
                        self.assertEqual(f"{name}-servicio-{service}" in groups, contratado, (name, services, service))
        finally:
            tenant_tool.TENANTS = original


class SalidasGeneradasTest(unittest.TestCase):
    def read(self, relative):
        return (ROOT / relative).read_text(encoding="utf-8")

    def test_superior_no_tiene_apoderados_ni_bloqueo_entre_instituciones(self):
        realm = json.loads(self.read("tenants/edu/keycloak/realm.json.template"))
        groups = {g["name"] for g in realm["groups"]}
        self.assertIn("edu-docentes", groups)
        self.assertIn("edu-alumnos", groups)
        self.assertNotIn("edu-apoderados", groups)
        self.assertNotIn("_9ZXXX,1,Hangup", self.read("tenants/edu/asterisk/extensions.conf"))

    def test_nginx_publica_el_aula_con_autenticacion(self):
        nginx = self.read("tenants/nginx/tenant-edu.conf")
        self.assertIn("location /edu/aula/", nginx)
        self.assertIn("proxy_pass http://nexo-education:8080/;", nginx)
        self.assertIn("X-Nexo-Tenant edu", nginx)

    def test_empresa_no_publica_aula(self):
        self.assertNotIn("/acme/aula/", self.read("tenants/nginx/tenant-acme.conf"))

    def test_colegio_endurece_dialplan_matrix_y_grupos(self):
        with tempfile.TemporaryDirectory() as tmp:
            original = tenant_tool.TENANTS
            tenant_tool.TENANTS = Path(tmp)
            try:
                tenant = edu()
                tenant_tool.render_asterisk(tenant)
                tenant_tool.render_keycloak(tenant)
                tenant_tool.render_matrix(tenant)
                tenant_tool.render_nginx(tenant, 9)
                base = Path(tmp)
                dialplan = (base / "col/asterisk/extensions.conf").read_text(encoding="utf-8")
                self.assertIn("exten => _9ZXXX", dialplan)
                self.assertIn("Hangup", dialplan.split("_9ZXXX", 1)[1].split("exten =>", 1)[0] + dialplan.split("_9ZXXX", 1)[1][:200])
                realm = json.loads((base / "col/keycloak/realm.json.template").read_text(encoding="utf-8"))
                groups = {g["name"] for g in realm["groups"]}
                self.assertTrue({"col-docentes", "col-alumnos", "col-apoderados"} <= groups)
                synapse = (base / "col/matrix/homeserver.yaml.template").read_text(encoding="utf-8")
                self.assertIn("enable_room_list_search: false", synapse)
                self.assertIn("allow_public_rooms_without_auth: false", synapse)
                self.assertIn("allow_public_rooms_over_federation: false", synapse)
                nginx = (base / "nginx/tenant-col.conf").read_text(encoding="utf-8")
                self.assertIn("location /col/aula/", nginx)
            finally:
                tenant_tool.TENANTS = original


if __name__ == "__main__":
    unittest.main()
