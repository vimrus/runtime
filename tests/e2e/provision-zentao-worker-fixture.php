<?php
declare(strict_types=1);

/**
 * Provision an isolated MySQL database for ZenTao worker E2E tests.
 *
 * Usage:
 *   php provision-zentao-worker-fixture.php <release-dir> <source-my.php> <db-name> [--with-demo] [--replace-config] [--web-root=/]
 *   php provision-zentao-worker-fixture.php --drop <release-dir> <source-my.php> <db-name>
 *
 * The database name must start with zt_worker_ to prevent accidental changes
 * to regular development or production databases.
 */

if($argc < 5 || $argc > 7)
{
    fwrite(STDERR, "usage: provision-zentao-worker-fixture.php [--drop] <release-dir> <source-my.php> <db-name> [--with-demo] [--replace-config] [--web-root=/]\n");
    exit(2);
}

$drop      = $argv[1] === '--drop';
$offset    = $drop ? 1 : 0;
$release   = rtrim($argv[1 + $offset], '/');
$source    = $argv[2 + $offset];
$dbName    = $argv[3 + $offset];
$options   = $drop ? array() : array_slice($argv, 4 + $offset);
$withDemo  = in_array('--with-demo', $options, true);
$replaceConfig = in_array('--replace-config', $options, true);
$webRoot = '/';
foreach($options as $option)
{
    if(str_starts_with($option, '--web-root=')) $webRoot = substr($option, strlen('--web-root='));
    if(!in_array($option, array('--with-demo', '--replace-config'), true) && !str_starts_with($option, '--web-root='))
    {
        fwrite(STDERR, "unsupported option: {$option}\n");
        exit(2);
    }
}
$webRoot = '/' . trim($webRoot, '/') . '/';
if($webRoot === '//') $webRoot = '/';
if(!preg_match('/^zt_worker_[a-z0-9_]+$/', $dbName))
{
    fwrite(STDERR, "database name must match ^zt_worker_[a-z0-9_]+$\n");
    exit(2);
}
if(!is_dir($release) || !is_file($release . '/db/zentao.sql') || !is_file($source))
{
    fwrite(STDERR, "release tree or source config is missing\n");
    exit(2);
}

$sourceText = file_get_contents($source);
if($sourceText === false)
{
    fwrite(STDERR, "cannot read source config\n");
    exit(1);
}

$readValue = static function(string $key) use ($sourceText): string
{
    if(!preg_match('/config->db->' . preg_quote($key, '/') . '\s*=\s*([^;]+);/', $sourceText, $matches)) return '';
    return trim($matches[1], " \t\r\n'\"");
};

$driver   = $readValue('driver');
$host     = $readValue('host');
$port     = $readValue('port');
$user     = $readValue('user');
$password = $readValue('password');
if($driver !== 'mysql' || $host === '' || $port === '' || $user === '')
{
    fwrite(STDERR, "source config must contain MySQL host, port and user\n");
    exit(2);
}

$options = array(
    PDO::ATTR_ERRMODE            => PDO::ERRMODE_EXCEPTION,
    PDO::ATTR_DEFAULT_FETCH_MODE => PDO::FETCH_ASSOC,
    PDO::MYSQL_ATTR_MULTI_STATEMENTS => true,
);

try
{
    $pdo = new PDO("mysql:host={$host};port={$port};charset=utf8mb4", $user, $password, $options);
    if($drop)
    {
        $pdo->exec("DROP DATABASE IF EXISTS `{$dbName}`");
        $configFile = $release . '/config/my.php';
        if(is_file($configFile) && !unlink($configFile))
        {
            fwrite(STDERR, "database dropped but temporary config could not be removed\n");
            exit(1);
        }
        echo "dropped {$dbName}\n";
        exit(0);
    }

    $configFile = $release . '/config/my.php';
    if(file_exists($configFile) && !$replaceConfig)
    {
        fwrite(STDERR, "refusing to overwrite existing config/my.php without --replace-config\n");
        exit(2);
    }

    $pdo->exec("DROP DATABASE IF EXISTS `{$dbName}`");
    $pdo->exec("CREATE DATABASE `{$dbName}` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci");

    $schema = file_get_contents($release . '/db/zentao.sql');
    if($schema === false) throw new RuntimeException('cannot read db/zentao.sql');
    $pdo->exec(str_replace('__DATABASE__', $dbName, $schema));
    $pdo->exec("USE `{$dbName}`");

    if($withDemo)
    {
        $demo = file_get_contents($release . '/db/demo.sql');
        if($demo === false) throw new RuntimeException('cannot read db/demo.sql');
        $pdo->exec($demo);
    }

    $version = trim((string)file_get_contents($release . '/VERSION'));
    if(preg_match('/\$config->version\s*=\s*[\'"]([^\'"]+)[\'"]\s*;/', $sourceText, $versionMatches)) $version = $versionMatches[1];
    if(preg_match('/\$config->edition\s*=\s*[\'"]([^\'"]+)[\'"]\s*;/', (string)file_get_contents($release . '/config/ext/edition.php'), $editionMatches))
    {
        $edition = $editionMatches[1];
        $editionFiles = array('biz' => 'zentaobiz.php', 'max' => 'zentaomax.php', 'ipd' => 'ipd.php');
        if(isset($editionFiles[$edition]))
        {
            $editionConfig = (string)file_get_contents($release . '/config/ext/' . $editionFiles[$edition]);
            if(preg_match('/\$config->' . $edition . 'Version\s*=\s*[\'"]([^\'"]+)[\'"]\s*;/', $editionConfig, $editionVersionMatches))
            {
                $version = $edition . $editionVersionMatches[1];
            }
        }
    }
    $account  = 'admin';
    $realname = 'Worker Fixture Admin';
    $hash     = md5('Wrs8!Fixture#2026');
    $vision   = 'or,rnd,lite';

    $pdo->exec('DELETE FROM `zt_user`');
    $pdo->exec('DELETE FROM `zt_company`');
    $pdo->exec("INSERT INTO `zt_company` (`name`, `admins`) VALUES ('Worker Fixture', ',{$account},')");
    $pdo->exec("INSERT INTO `zt_user` (`company`, `account`, `realname`, `password`, `visions`) VALUES (1, '{$account}', '{$realname}', '{$hash}', '{$vision}')");
    $pdo->exec("DELETE FROM `zt_config` WHERE `owner` = 'system' AND `module` = 'common' AND `section` = 'global' AND `key` = 'version'");
    $pdo->exec("INSERT INTO `zt_config` (`vision`, `owner`, `module`, `section`, `key`, `value`) VALUES ('', 'system', 'common', 'global', 'version', '{$version}')");

    $tableCount = (int)$pdo->query('SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = ' . $pdo->quote($dbName))->fetchColumn();
    if($tableCount < 200) throw new RuntimeException("schema import created only {$tableCount} tables");

    $config = preg_replace(
        "/\\\$config->db->name\\s*=\\s*[^;]+;/",
        "\$config->db->name     = '" . $dbName . "';",
        $sourceText,
        1,
        $configReplacements
    );
    if($config !== null)
    {
        $config = preg_replace(
            '/\$config->webRoot\s*=\s*getWebRoot\(\);/',
            "\$config->webRoot        = '" . $webRoot . "';",
            $config,
            1
        );
    }
    if($config === null || $configReplacements !== 1 || file_put_contents($configFile, $config) === false)
    {
        throw new RuntimeException('cannot write temporary config/my.php');
    }

    foreach(array('install.php', 'upgrade.php') as $installer)
    {
        $installerFile = $release . '/www/' . $installer;
        if(is_file($installerFile) && !unlink($installerFile)) throw new RuntimeException("cannot remove {$installer} after provisioning");
    }

    printf("provisioned %s with %d tables, login admin, version %s\n", $dbName, $tableCount, $version);
}
catch(Throwable $exception)
{
    fwrite(STDERR, $exception->getMessage() . "\n");
    exit(1);
}
