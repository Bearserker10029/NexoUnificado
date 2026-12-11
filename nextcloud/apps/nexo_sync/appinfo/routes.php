<?php
return ['routes' => [
    ['name' => 'page#index', 'url' => '/', 'verb' => 'GET'],
    ['name' => 'services#disabled', 'url' => '/servicios', 'verb' => 'GET'],
    ['name' => 'page#create', 'url' => '/sectores', 'verb' => 'POST'],
    ['name' => 'page#toggleAssistant', 'url' => '/assistant', 'verb' => 'POST'],
    ['name' => 'alliance#request', 'url' => '/alianzas', 'verb' => 'POST'],
    ['name' => 'alliance#accept', 'url' => '/alianzas/aceptar', 'verb' => 'POST'],
    ['name' => 'alliance#revoke', 'url' => '/alianzas/revocar', 'verb' => 'POST'],
    ['name' => 'alliance#members', 'url' => '/alianzas/participantes', 'verb' => 'POST'],
]];
