<?php

$codeVersion = is_file(__DIR__ . '/worker-code-version.php') ? (string)require __DIR__ . '/worker-code-version.php' : '';

$handler = static function () use ($codeVersion): void {
    if(basename(__FILE__) === 'bridge.php')
    {
        if(($_SERVER['REQUEST_METHOD'] ?? 'GET') !== 'POST')
        {
            header('Allow: POST');
            http_response_code(405);
            echo '{"error":"method_not_allowed"}';
            return;
        }
        if(($_GET['endpoint'] ?? '') !== 'capabilities')
        {
            http_response_code(404);
            echo '{"error":"not_found"}';
            return;
        }
    }
    if(isset($_GET['throw'])) throw new RuntimeException('worker fixture failure');
    if(isset($_GET['delay']) && is_numeric($_GET['delay'])) usleep(max(0, min(100000, (int)$_GET['delay'])));

    $sessionProbe = null;
    if(isset($_GET['sessionSet']) && is_string($_GET['sessionSet']))
    {
        session_start();
        $_SESSION['workerProbe'] = $_GET['sessionSet'];
        $sessionProbe = $_GET['sessionSet'];
        session_write_close();
    }
    elseif(isset($_GET['sessionGet']))
    {
        session_start();
        $sessionProbe = isset($_SESSION['workerProbe']) ? $_SESSION['workerProbe'] : null;
        session_write_close();
    }

    header('Content-Type: application/json');
    echo json_encode(array(
        'probe'   => isset($_GET['probe']) && is_string($_GET['probe']) ? $_GET['probe'] : '',
        'session' => $sessionProbe,
        'codeVersion' => $codeVersion,
        'php'     => PHP_VERSION,
        'zts'     => (bool) PHP_ZTS,
        'ioncube' => extension_loaded('ionCube Loader'),
    ));
};

if(php_sapi_name() === 'frankenphp' && isset($_SERVER['FRANKENPHP_WORKER']))
{
    while(\frankenphp_handle_request($handler))
    {
        gc_collect_cycles();
    }
}
else
{
    $handler();
}
