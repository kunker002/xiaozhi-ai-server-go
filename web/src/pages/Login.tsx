import {useState} from 'react';
import {Center} from '@astryxdesign/core/Center';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Button} from '@astryxdesign/core/Button';
import {Banner} from '@astryxdesign/core/Banner';
import {api, errorMessage, setToken} from '../api';

export function LoginPage({onLogin}: {onLogin: () => void}) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async () => {
    setLoading(true);
    setError('');
    try {
      const res = await api.login(username, password);
      setToken(res.token);
      onLogin();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Center height="100dvh">
      <Card width={380} maxWidth="100%" padding={6} elevation="med">
        <VStack gap={5}>
          <VStack gap={1}>
            <Heading level={1}>小智 AI 控制台</Heading>
            <Text color="secondary">登录以管理智能体、模型与设备</Text>
          </VStack>
          {error && <Banner status="error" title={error} />}
          <TextInput label="用户名" value={username} onChange={setUsername} autoComplete="username" />
          <TextInput
            label="密码"
            type="password"
            value={password}
            onChange={setPassword}
            onEnter={submit}
            autoComplete="current-password"
            hasAutoFocus
          />
          <Button label="登录" variant="primary" isLoading={loading} onClick={submit} width="100%" />
        </VStack>
      </Card>
    </Center>
  );
}
